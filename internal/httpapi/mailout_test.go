package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"mzinbox/internal/mailout"
)

func TestForgotByEmailSMTP(t *testing.T) {
	a, web, smtpAddr := testSetup(t)
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	u := newAdmin(t, web.URL)

	if c, _ := u.do("POST", "/api/auth/forgot", `{"email":"x@y.test"}`); c != 400 {
		t.Errorf("forgot without mail config = %d", c)
	}
	if _, me := u.do("GET", "/api/me", ""); me["email_reset"] != false {
		t.Errorf("email_reset before config = %v", me["email_reset"])
	}
	host, port, _ := net.SplitHostPort(smtpAddr)
	p, _ := strconv.Atoi(port)
	cfg := fmt.Sprintf(`{"provider":"smtp","from":"MZInbox <noreply@sender.test>","smtp_host":%q,"smtp_port":%d,"smtp_tls":"none"}`, host, p)
	if c, out := ad.do("PUT", "/admin/api/mail-out", cfg); c != 200 || out["ready"] != true {
		t.Fatalf("save mail-out = %d %v", c, out)
	}
	if _, me := u.do("GET", "/api/me", ""); me["email_reset"] != true {
		t.Errorf("email_reset after config = %v", me["email_reset"])
	}

	u.do("POST", "/api/auth/signup", `{"email":"ann@mail.example.test","password":"correct-horse-8"}`)
	v := newAdmin(t, web.URL)
	if c, _ := v.do("POST", "/api/auth/forgot", `{"email":"nobody@mail.example.test"}`); c != 200 {
		t.Errorf("unknown email = %d", c)
	}
	if c, _ := v.do("POST", "/api/auth/forgot", `{"email":"ann@mail.example.test"}`); c != 200 {
		t.Fatalf("forgot = %d", c)
	}
	var link string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && link == ""; time.Sleep(50 * time.Millisecond) {
		list, _ := a.Store.Inbox(t.Context(), "ann@mail.example.test")
		if len(list) == 1 {
			m, _ := a.Store.Get(t.Context(), "ann@mail.example.test", list[0].ID)
			link = regexp.MustCompile(`/login#reset=([A-Za-z0-9_-]+)`).FindStringSubmatch(m.Text)[1]
		}
	}
	if list, _ := a.Store.Inbox(t.Context(), "nobody@mail.example.test"); len(list) != 0 {
		t.Error("mail sent for an unknown account")
	}
	if link == "" {
		t.Fatal("no reset mail arrived")
	}
	if c, _ := v.do("POST", "/api/auth/recover", fmt.Sprintf(`{"token":%q,"password":"from-the-email-1"}`, link)); c != 200 {
		t.Fatalf("recover with emailed token = %d", c)
	}
	if c, _ := newAdmin(t, web.URL).do("POST", "/api/auth/login", `{"email":"ann@mail.example.test","password":"from-the-email-1"}`); c != 200 {
		t.Errorf("login with new password = %d", c)
	}
	if _, out := ad.do("GET", "/admin/api/mail-out", ""); strings.Contains(mustJSON(out), "smtp_pass\":\"") {
		t.Errorf("secret leaked: %v", out)
	}
}

func TestMailOutAPIs(t *testing.T) {
	var got []map[string]any
	var auth []string
	suppress := false
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &b)
		got = append(got, b)
		auth = append(auth, r.Header.Get("Authorization"))
		if strings.Contains(r.URL.Path, "/email/sending/send") {
			if suppress {
				fmt.Fprint(w, `{"success":true,"result":{"suppressed_recipients":["x@y.test"]}}`)
				return
			}
			fmt.Fprint(w, `{"success":true,"result":{"delivered":["x@y.test"]}}`)
			return
		}
		fmt.Fprint(w, `{"id":"re_1"}`)
	}))
	defer fake.Close()
	oldR, oldC := mailout.ResendURL, mailout.CFSendingURL
	mailout.ResendURL = fake.URL + "/emails"
	mailout.CFSendingURL = func(a string) string { return fake.URL + "/accounts/" + a + "/email/sending/send" }
	defer func() { mailout.ResendURL, mailout.CFSendingURL = oldR, oldC }()

	_, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)

	ad.do("PUT", "/admin/api/mail-out", `{"provider":"resend","from":"Box <noreply@x.test>","resend_key":"re_secret"}`)
	ad.do("PUT", "/admin/api/mail-out", `{"provider":"resend","from":"Box <noreply@x.test>"}`)
	if c, out := ad.do("POST", "/admin/api/mail-out/test", `{"to":"x@y.test"}`); c != 200 {
		t.Fatalf("resend test = %d %v", c, out)
	}
	if auth[0] != "Bearer re_secret" || got[0]["from"] != "Box <noreply@x.test>" {
		t.Errorf("resend call: %v %v", auth, got[0])
	}

	ad.do("PUT", "/admin/api/mail-out", `{"provider":"cloudflare","from":"Box <noreply@x.test>","cf_account":"acc1","cf_token":"cf_secret"}`)
	if c, out := ad.do("POST", "/admin/api/mail-out/test", `{"to":"x@y.test"}`); c != 200 {
		t.Fatalf("cloudflare test = %d %v", c, out)
	}
	if auth[1] != "Bearer cf_secret" || got[1]["from"].(map[string]any)["address"] != "noreply@x.test" {
		t.Errorf("cloudflare call: %v %v", auth, got[1])
	}
	suppress = true
	if c, _ := ad.do("POST", "/admin/api/mail-out/test", `{"to":"x@y.test"}`); c != 502 {
		t.Errorf("suppressed recipient = %d, want 502", c)
	}
}
