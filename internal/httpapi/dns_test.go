package httpapi

import (
	"bufio"
	"context"
	"net"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"mzinbox/internal/app"
	"mzinbox/internal/config"
	"mzinbox/internal/smtp"
	"mzinbox/internal/store"
)

func TestCloudflareIPDetection(t *testing.T) {
	cfIPs := []string{
		"104.21.12.34",
		"104.26.1.2",
		"172.67.200.5",
		"173.245.48.1",
		"162.159.135.42",
		"::ffff:104.21.12.34",
		"2606:4700:3031::ac43:c805",
		"2400:cb00::1",
		"2a06:98c1::1",
	}
	for _, ip := range cfIPs {
		if !isCloudflareIPStr(ip) {
			t.Errorf("isCloudflareIPStr(%q) = false, want true", ip)
		}
	}
	otherIPs := []string{
		"203.0.113.10",
		"198.51.100.4",
		"1.1.1.1",
		"8.8.8.8",
		"127.0.0.1",
		"2001:db8::1",
		"not-an-ip",
		"",
	}
	for _, ip := range otherIPs {
		if isCloudflareIPStr(ip) {
			t.Errorf("isCloudflareIPStr(%q) = true, want false", ip)
		}
	}
}

func TestParsePublicIPs(t *testing.T) {
	got := parsePublicIPs(" 203.0.113.10 , 104.21.5.6 , 2001:db8::1 , 203.0.113.10 , 2606:4700::1 , garbage , ::ffff:198.51.100.9 ")
	want := []string{"203.0.113.10", "2001:db8::1", "198.51.100.9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parsePublicIPs = %v, want %v", got, want)
	}
	if empty := parsePublicIPs("104.21.5.6, 172.67.1.2, 2606:4700::1"); len(empty) != 0 {
		t.Errorf("cloudflare-only input returned %v, want empty", empty)
	}
}

func TestPort25Helpers(t *testing.T) {
	direct := []string{":25", "0.0.0.0:25", "[::]:25", "203.0.113.10:25"}
	for _, a := range direct {
		if !isDirectPort25(a) {
			t.Errorf("isDirectPort25(%q) = false, want true", a)
		}
		if isLoopbackPort25(a) {
			t.Errorf("isLoopbackPort25(%q) = true, want false", a)
		}
	}
	loopback := []string{"127.0.0.1:25", "[::1]:25", "localhost:25"}
	for _, a := range loopback {
		if isDirectPort25(a) {
			t.Errorf("isDirectPort25(%q) = true, want false", a)
		}
		if !isLoopbackPort25(a) {
			t.Errorf("isLoopbackPort25(%q) = false, want true", a)
		}
	}
	other := []string{"", ":2525", "127.0.0.1:2525", "0.0.0.0:2525"}
	for _, a := range other {
		if isDirectPort25(a) || isLoopbackPort25(a) {
			t.Errorf("addr %q should not match port 25 helpers", a)
		}
	}
}

func TestProbeSMTPTarget(t *testing.T) {
	a, _, smtpAddr := testSetup(t)
	ctx := t.Context()

	// 1. Real MZInbox SMTP server must pass the self-probe.
	if !probeSMTPTarget(ctx, smtpAddr, a) {
		t.Errorf("probeSMTPTarget(%s) = false, want true for MZInbox SMTP", smtpAddr)
	}

	// 2. A foreign SMTP server (e.g. Postfix on port 25) must NOT pass.
	foreignLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer foreignLn.Close()
	go func() {
		for {
			c, err := foreignLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("220 mail.example.test ESMTP Postfix\r\n"))
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					up := strings.ToUpper(strings.TrimSpace(line))
					if strings.HasPrefix(up, "EHLO") || strings.HasPrefix(up, "HELO") {
						_, _ = conn.Write([]byte("250 mail.example.test\r\n"))
					} else if strings.HasPrefix(up, "QUIT") {
						_, _ = conn.Write([]byte("221 Bye\r\n"))
						return
					}
				}
			}(c)
		}
	}()
	if probeSMTPTarget(ctx, foreignLn.Addr().String(), a) {
		t.Errorf("probeSMTPTarget(foreign MTA) = true, want false")
	}

	// 3. Closed port must return false quickly.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().String()
	closedLn.Close()
	if probeSMTPTarget(ctx, closedAddr, a) {
		t.Errorf("probeSMTPTarget(closed port) = true, want false")
	}
}

func TestAdminDomainsDNSInfo(t *testing.T) {
	newEnv := func(cfg config.Config, lookup func(context.Context, string) ([]string, error), port25 bool) (*app.App, *adminClient) {
		t.Helper()
		st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		a, err := app.New(t.Context(), cfg, st)
		if err != nil {
			t.Fatal(err)
		}
		srv := New(a, "test")
		srv.lookupHost = lookup
		srv.probePort25 = func(context.Context) bool { return port25 }
		web := httptest.NewServer(srv.Handler())
		t.Cleanup(web.Close)
		ad := newAdmin(t, web.URL)
		if code, _ := ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`); code != 200 {
			t.Fatalf("login = %d", code)
		}
		return a, ad
	}

	baseCfg := func() config.Config {
		return config.Config{
			Brand:         "MZInbox",
			Domains:       []string{"mail.zmebase.com"},
			SMTPAddr:      ":2525",
			TTL:           time.Hour,
			MaxSize:       1 << 20,
			PerInbox:      3,
			Hostname:      "mail.zmebase.com",
			NewPerHour:    10,
			ReadsPerMin:   100,
			SMTPPerMin:    100,
			AdminPassword: "correct-horse-battery",
		}
	}

	t.Run("proxied hostname without public IP never returns Cloudflare IPs", func(t *testing.T) {
		_, ad := newEnv(baseCfg(), func(context.Context, string) ([]string, error) {
			return []string{"104.21.45.67", "172.67.180.12", "2606:4700:3030::ac43:b40c"}, nil
		}, false)
		code, out := ad.do("GET", "/admin/api/domains", "")
		if code != 200 {
			t.Fatalf("status = %d", code)
		}
		if ips, _ := out["ips"].([]any); len(ips) != 0 {
			t.Errorf("ips = %v, want empty (never Cloudflare proxy IPs)", ips)
		}
		if out["hostname_proxied"] != true {
			t.Errorf("hostname_proxied = %v, want true", out["hostname_proxied"])
		}
		if out["smtp_port25"] != false {
			t.Errorf("smtp_port25 = %v, want false", out["smtp_port25"])
		}
		if out["smtp_addr"] != ":2525" {
			t.Errorf("smtp_addr = %v, want :2525", out["smtp_addr"])
		}
	})

	t.Run("explicit MZINBOX_PUBLIC_IP returned while proxied hostname flagged", func(t *testing.T) {
		cfg := baseCfg()
		cfg.PublicIP = "203.0.113.42, 104.21.1.1, 2001:db8::42"
		_, ad := newEnv(cfg, func(context.Context, string) ([]string, error) {
			return []string{"104.21.45.67"}, nil
		}, true)
		code, out := ad.do("GET", "/admin/api/domains", "")
		if code != 200 {
			t.Fatalf("status = %d", code)
		}
		ips, _ := out["ips"].([]any)
		if len(ips) != 2 || ips[0] != "203.0.113.42" || ips[1] != "2001:db8::42" {
			t.Errorf("ips = %v, want [203.0.113.42 2001:db8::42]", ips)
		}
		if out["hostname_proxied"] != true || out["smtp_port25"] != true {
			t.Errorf("proxied=%v port25=%v", out["hostname_proxied"], out["smtp_port25"])
		}
	})

	t.Run("direct port 25 config reports smtp_port25 true without probing", func(t *testing.T) {
		cfg := baseCfg()
		cfg.SMTPAddr = ":25"
		st, err := store.Open(filepath.Join(t.TempDir(), "p25.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		a, err := app.New(t.Context(), cfg, st)
		if err != nil {
			t.Fatal(err)
		}
		srv := New(a, "test")
		srv.lookupHost = func(context.Context, string) ([]string, error) {
			return []string{"203.0.113.42"}, nil
		}
		// Leave srv.probePort25 nil to exercise checkPort25 directly.
		if !srv.smtpPort25(t.Context()) {
			t.Errorf("smtpPort25 with SMTPAddr=:25 = false, want true")
		}
		if srv.hostnameProxied(t.Context()) {
			t.Errorf("hostnameProxied for 203.0.113.42 = true, want false")
		}
		_ = smtp.NewServer(a)
	})
}
