package httpapi

import (
	"context"
	"net"
	"net/netip"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"mzinbox/internal/app"
	"mzinbox/internal/store"
)

// Official Cloudflare proxy IPv4 and IPv6 ranges (cloudflare.com/ips-v4, /ips-v6).
var cloudflarePrefixes = []netip.Prefix{
	// IPv4
	netip.MustParsePrefix("173.245.48.0/20"),
	netip.MustParsePrefix("103.21.244.0/22"),
	netip.MustParsePrefix("103.22.200.0/22"),
	netip.MustParsePrefix("103.31.4.0/22"),
	netip.MustParsePrefix("141.101.64.0/18"),
	netip.MustParsePrefix("108.162.192.0/18"),
	netip.MustParsePrefix("190.93.240.0/20"),
	netip.MustParsePrefix("188.114.96.0/20"),
	netip.MustParsePrefix("197.234.240.0/22"),
	netip.MustParsePrefix("198.41.128.0/17"),
	netip.MustParsePrefix("162.158.0.0/15"),
	netip.MustParsePrefix("104.16.0.0/13"),
	netip.MustParsePrefix("104.24.0.0/14"),
	netip.MustParsePrefix("172.64.0.0/13"),
	netip.MustParsePrefix("131.0.72.0/22"),
	// IPv6
	netip.MustParsePrefix("2400:cb00::/32"),
	netip.MustParsePrefix("2606:4700::/32"),
	netip.MustParsePrefix("2803:f800::/32"),
	netip.MustParsePrefix("2405:b500::/32"),
	netip.MustParsePrefix("2405:8100::/32"),
	netip.MustParsePrefix("2a06:98c0::/29"),
	netip.MustParsePrefix("2c0f:f248::/32"),
}

func isCloudflareIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	for _, p := range cloudflarePrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func isCloudflareIPStr(raw string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	return err == nil && isCloudflareIP(addr)
}

// parsePublicIPs parses comma-separated IP addresses from MZINBOX_PUBLIC_IP,
// dropping invalid entries, duplicates, and any Cloudflare proxy IPs.
func parsePublicIPs(raw string) []string {
	out := []string{}
	seen := map[netip.Addr]bool{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		addr, err := netip.ParseAddr(part)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if isCloudflareIP(addr) || seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, addr.String())
	}
	return out
}

func (s *Server) publicIPs() []string {
	return parsePublicIPs(s.a.Cfg.PublicIP)
}

func (s *Server) resolveHost(ctx context.Context, host string) ([]string, error) {
	if s.lookupHost != nil {
		return s.lookupHost(ctx, host)
	}
	return net.DefaultResolver.LookupHost(ctx, host)
}

// hostnameProxied reports whether the configured hostname currently resolves
// to Cloudflare proxy IP ranges.
func (s *Server) hostnameProxied(ctx context.Context) bool {
	host := strings.TrimSuffix(strings.TrimSpace(s.a.Cfg.Hostname), ".")
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return isCloudflareIP(addr)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := s.resolveHost(ctx, host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if isCloudflareIPStr(ip) {
			return true
		}
	}
	return false
}

// isDirectPort25 reports whether addr binds port 25 on a non-loopback interface.
func isDirectPort25(addr string) bool {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port != "25" {
		return false
	}
	return !isLoopbackHost(host)
}

// isLoopbackPort25 reports whether addr binds port 25 only on a loopback interface.
func isLoopbackPort25(addr string) bool {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || port != "25" {
		return false
	}
	return isLoopbackHost(host)
}

func isLoopbackHost(host string) bool {
	if host == "" || host == "0.0.0.0" || host == "::" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback()
	}
	return false
}

// probeSMTPTarget connects to target, presents a one-time EHLO token, and
// reports whether this MZInbox instance's SMTP backend received that token.
func probeSMTPTarget(ctx context.Context, target string, a *app.App) bool {
	tok := "probe-" + store.RandHex(8) + ".mzinbox.invalid"
	a.BeginSMTPProbe(tok)
	ended := false
	defer func() {
		if !ended {
			a.EndSMTPProbe(tok)
		}
	}()

	d := net.Dialer{Timeout: 600 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return false
	}
	_ = conn.SetDeadline(time.Now().Add(600 * time.Millisecond))
	tp := textproto.NewConn(conn)
	defer tp.Close()

	if code, _, err := tp.ReadResponse(220); err != nil || code != 220 {
		return false
	}
	id, err := tp.Cmd("EHLO %s", tok)
	if err != nil {
		return false
	}
	tp.StartResponse(id)
	_, _, err = tp.ReadResponse(250)
	tp.EndResponse(id)
	if err != nil {
		return false
	}
	_, _ = tp.Cmd("QUIT")
	ended = true
	return a.EndSMTPProbe(tok)
}

func (s *Server) smtpPort25(ctx context.Context) bool {
	if s.probePort25 != nil {
		return s.probePort25(ctx)
	}
	return s.checkPort25(ctx)
}

// checkPort25 reports whether port 25 on this host reaches MZInbox's SMTP server.
func (s *Server) checkPort25(ctx context.Context) bool {
	addr := strings.TrimSpace(s.a.Cfg.SMTPAddr)
	if addr == "" {
		return false
	}
	if isDirectPort25(addr) {
		return true
	}
	var targets []string
	if !isLoopbackPort25(addr) {
		targets = append(targets, "127.0.0.1:25")
	}
	for _, ip := range s.publicIPs() {
		targets = append(targets, net.JoinHostPort(ip, "25"))
	}
	if len(targets) == 0 {
		return false
	}

	pctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	results := make(chan bool, len(targets))
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			ok := probeSMTPTarget(pctx, target, s.a)
			if ok {
				cancel()
			}
			results <- ok
		}(t)
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	for ok := range results {
		if ok {
			return true
		}
	}
	return false
}
