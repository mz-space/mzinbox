package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	gosmtp "github.com/emersion/go-smtp"

	"mzinbox/internal/app"
	"mzinbox/internal/cloudflare"
	"mzinbox/internal/config"
	"mzinbox/internal/mail"
	"mzinbox/internal/smtp"
	"mzinbox/internal/store"
)

func testSetup(t *testing.T) (*app.App, *httptest.Server, string) {
	t.Helper()
	cfg := config.Config{
		Brand: "MZInbox", Domains: []string{"mail.example.test"}, TTL: time.Hour, MaxSize: 1 << 20,
		PerInbox: 3, Hostname: "mail.example.test", NewPerHour: 2, ReadsPerMin: 100, SMTPPerMin: 100, AdminPassword: "correct-horse-battery",
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := app.New(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := smtp.NewServer(a)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	web := httptest.NewServer(New(a, "test").Handler())
	t.Cleanup(web.Close)
	return a, web, ln.Addr().String()
}

const sample = "From: Shop <noreply@shop.example>\r\nTo: abc@mail.example.test\r\nSubject: =?UTF-8?B?Q29uZmlybSB5b3VyIGNvZGU=?=\r\n" +
	"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
	"--B\r\nContent-Type: multipart/alternative; boundary=A\r\n\r\n" +
	"--A\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nYour code is 123456\r\n" +
	"--A\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Your code is <b>123456</b></p><script>alert(1)</script>\r\n--A--\r\n" +
	"--B\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"note.txt\"\r\n\r\nhello file\r\n--B--\r\n"

func sendPlain(addr, from string, to []string, msg string) error {
	c, err := gosmtp.Dial(addr)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello("sender.test"); err != nil {
		return err
	}
	if err := c.Mail(from, nil); err != nil {
		return err
	}
	for _, r := range to {
		if err := c.Rcpt(r, nil); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func getJSON(t *testing.T, url string, out any) int {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	_ = json.NewDecoder(r.Body).Decode(out)
	return r.StatusCode
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestEndToEnd(t *testing.T) {
	_, web, smtpAddr := testSetup(t)
	if err := sendPlain(smtpAddr, "bounce@shop.example", []string{"ABC@mail.example.test"}, sample); err != nil {
		t.Fatalf("send: %v", err)
	}
	var inbox struct {
		Messages []store.Summary `json:"messages"`
	}
	if code := getJSON(t, web.URL+"/api/inbox/abc@mail.example.test", &inbox); code != 200 || len(inbox.Messages) != 1 {
		t.Fatalf("inbox %d %+v", code, inbox)
	}
	s := inbox.Messages[0]
	if s.Subject != "Confirm your code" || s.From != "Shop <noreply@shop.example>" || s.Snippet != "Your code is 123456" || !s.HasHTML || s.Attachments != 1 {
		t.Errorf("summary = %+v", s)
	}
	var m map[string]any
	getJSON(t, web.URL+"/api/inbox/abc@mail.example.test/"+s.ID, &m)
	if !strings.Contains(m["html"].(string), "<b>123456</b>") || m["mail_from"] != "bounce@shop.example" {
		t.Errorf("message = %v", m)
	}
	r, _ := http.Get(web.URL + "/api/inbox/abc@mail.example.test/" + s.ID + "/file/0")
	b := make([]byte, 64)
	n, _ := r.Body.Read(b)
	r.Body.Close()
	if strings.TrimSpace(string(b[:n])) != "hello file" || r.Header.Get("Content-Type") != "application/octet-stream" {
		t.Errorf("attachment = %q %s", b[:n], r.Header.Get("Content-Type"))
	}
	if code := getJSON(t, web.URL+"/api/inbox/other@mail.example.test/"+s.ID, &m); code != 404 {
		t.Errorf("cross-inbox read = %d", code)
	}
}

func TestNoRelayAndCaps(t *testing.T) {
	_, web, smtpAddr := testSetup(t)
	if err := sendPlain(smtpAddr, "a@b.example", []string{"x@gmail.com"}, "Subject: x\r\n\r\nx\r\n"); err == nil {
		t.Fatal("relay to a foreign domain must be refused")
	}
	for i := 0; i < 5; i++ {
		if err := sendPlain(smtpAddr, "a@b.example", []string{"cap@mail.example.test"}, "Subject: n\r\n\r\nx\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	var inbox struct {
		Messages []store.Summary `json:"messages"`
	}
	getJSON(t, web.URL+"/api/inbox/cap@mail.example.test", &inbox)
	if len(inbox.Messages) != 3 {
		t.Errorf("per-inbox cap: %d messages, want 3", len(inbox.Messages))
	}
	if code := getJSON(t, web.URL+"/api/inbox/x@gmail.com", &inbox); code != 404 {
		t.Errorf("foreign inbox = %d", code)
	}
}

func TestNewAddressLimits(t *testing.T) {
	_, web, _ := testSetup(t)
	post := func(body string) (int, map[string]any) {
		r, err := http.Post(web.URL+"/api/address", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}
	code, out := post(`{}`)
	if code != 200 || !strings.HasSuffix(out["address"].(string), "@mail.example.test") || len(out["address"].(string)) < 5+len("@mail.example.test") {
		t.Errorf("random = %d %v", code, out)
	}
	if code, out = post(`{"name":"My.Name"}`); code != 200 || out["address"] != "my.name@mail.example.test" {
		t.Errorf("custom = %d %v", code, out)
	}
	if code, _ = post(`{}`); code != 429 {
		t.Errorf("third address in the hour = %d, want 429", code)
	}
}

func TestExpire(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := mail.ParseMessage([]byte("Subject: old\r\n\r\nx\r\n"))
	id, _ := st.Save(t.Context(), "a@d.test", m, 10)
	if err := st.BackdateMessage(t.Context(), id, time.Now().Add(-2*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.Expire(t.Context(), store.Retention{TTL: time.Hour, KeepFor: time.Hour, PinFor: time.Hour}); n != 1 {
		t.Errorf("expired %d, want 1", n)
	}
}

func TestRetention(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	save := func(subj string, h int) string {
		id, err := st.Save(ctx, "a@d.test", mail.ParseMessage([]byte("Subject: "+subj+"\r\n\r\nx\r\n")), 10)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.BackdateMessage(ctx, id, time.Now().Add(-time.Duration(h)*time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		return id
	}
	old := save("old", 50)
	pinned := save("pinned", 40)
	mid := save("mid", 30)
	newest := save("newest", 3)
	if err := st.Pin(ctx, "a@d.test", pinned, true, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.Pin(ctx, "a@d.test", mid, true, 1); !errors.Is(err, store.ErrPinLimit) {
		t.Fatalf("second pin = %v, want ErrPinLimit", err)
	}
	rt := store.Retention{TTL: time.Hour, KeepLatest: 1, KeepFor: 48 * time.Hour, PinFor: 24 * time.Hour}
	if n, err := st.Expire(ctx, rt); err != nil || n != 2 {
		t.Fatalf("expired %d (%v), want 2 (old + mid)", n, err)
	}
	list, _ := st.Inbox(ctx, "a@d.test")
	got := map[string]bool{}
	for _, m := range list {
		got[m.ID] = true
	}
	if !got[pinned] || !got[newest] || got[old] || got[mid] {
		t.Fatalf("kept %v", got)
	}
	if !list[1].Pinned || rt.ExpiresAt(&list[0], 1) <= list[0].ReceivedAt+3600 {
		t.Errorf("pinned flag / newest expiry wrong: %+v", list)
	}
	if _, err := st.Save(ctx, "a@d.test", mail.ParseMessage([]byte("Subject: n2\r\n\r\nx\r\n")), 2); err != nil {
		t.Fatal(err)
	}
	list, _ = st.Inbox(ctx, "a@d.test")
	if len(list) != 2 || list[1].ID != pinned {
		t.Fatalf("after cap: %+v", list)
	}
}

func TestClientIPBehindCloudflare(t *testing.T) {
	s := &Server{a: &app.App{Cfg: config.Config{TrustProxy: true}}}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Real-IP", "172.68.1.1")
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := s.clientIP(r); got != "203.0.113.9" {
		t.Errorf("clientIP = %s", got)
	}
}

func TestQR(t *testing.T) {
	_, web, _ := testSetup(t)
	r, err := http.Get(web.URL + "/api/inbox/abc@mail.example.test/qr.svg")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b := make([]byte, 120)
	n, _ := r.Body.Read(b)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(string(b[:n]), "<svg") {
		t.Errorf("qr = %d %s %q", r.StatusCode, r.Header.Get("Content-Type"), b[:n])
	}
}

func TestStaticVersioning(t *testing.T) {
	_, web, _ := testSetup(t)
	r, err := http.Get(web.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1<<16)
	n, _ := io.ReadFull(r.Body, b)
	r.Body.Close()
	page := string(b[:n])
	if r.Header.Get("Cache-Control") != "no-cache, no-transform" || !strings.Contains(page, `/app.js?v=`) || !strings.Contains(page, `/app.css?v=`) {
		t.Fatalf("page not versioned: %s", r.Header.Get("Cache-Control"))
	}
	r, _ = http.Get(web.URL + "/app.js?v=x")
	r.Body.Close()
	if !strings.Contains(r.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("hashed asset cache = %q", r.Header.Get("Cache-Control"))
	}
}

type adminClient struct {
	t   *testing.T
	url string
	c   *http.Client
}

func newAdmin(t *testing.T, url string) *adminClient {
	jar, _ := cookiejar.New(nil)
	return &adminClient{t: t, url: url, c: &http.Client{Jar: jar}}
}

func (a *adminClient) do(method, path, body string) (int, map[string]any) {
	a.t.Helper()
	req, _ := http.NewRequest(method, a.url+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := a.c.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer r.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

func TestAdminFlow(t *testing.T) {
	a, web, smtpAddr := testSetup(t)
	ad := newAdmin(t, web.URL)
	if code, _ := ad.do("GET", "/admin/api/settings", ""); code != 401 {
		t.Fatalf("settings without sign-in = %d", code)
	}
	if code, _ := ad.do("POST", "/admin/api/login", `{"password":"nope"}`); code != 403 {
		t.Fatalf("bad password = %d", code)
	}
	if code, _ := ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`); code != 200 {
		t.Fatalf("login = %d", code)
	}
	code, out := ad.do("PUT", "/admin/api/settings", `{"forbidden":["boss"],"block_senders":["@spam.example"],"ttl_minutes":60}`)
	if code != 200 || out["ttl_minutes"].(float64) != 60 {
		t.Fatalf("settings put = %d %v", code, out)
	}
	if a.S().Forbidden[0] != "boss" || a.S().NameMax != 32 {
		t.Errorf("live settings = %+v", a.S())
	}
	r, _ := http.Post(web.URL+"/api/address", "application/json", strings.NewReader(`{"name":"b.o.s.s"}`))
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Errorf("reserved name (dotted) = %d", r.StatusCode)
	}
	if err := sendPlain(smtpAddr, "x@spam.example", []string{"a@mail.example.test"}, "Subject: s\r\n\r\nx\r\n"); err == nil {
		t.Error("blocked sender accepted")
	}
	if err := sendPlain(smtpAddr, "ok@fine.example", []string{"a@mail.example.test"}, "From: Bad <bad@sub.spam.example>\r\nSubject: s\r\n\r\nx\r\n"); err == nil {
		t.Error("blocked header From (subdomain) accepted")
	}
	if code, _ := ad.do("POST", "/admin/api/domains", `{"name":"Second.Example.test"}`); code != 200 {
		t.Fatalf("add domain = %d", code)
	}
	if code, _ := ad.do("PATCH", "/admin/api/domains/second.example.test", `{"default":true}`); code != 200 {
		t.Fatalf("default = %d", code)
	}
	var cfgOut map[string]any
	getJSON(t, web.URL+"/api/config", &cfgOut)
	if d := cfgOut["domains"].([]any); len(d) != 2 || d[0] != "second.example.test" {
		t.Errorf("public domains = %v", d)
	}
	ad.do("PATCH", "/admin/api/domains/mail.example.test", `{"public":false}`)
	if code, _ := ad.do("PATCH", "/admin/api/domains/second.example.test", `{"active":false}`); code != 409 {
		t.Errorf("disabling the last public domain = %d, want 409", code)
	}
	if err := sendPlain(smtpAddr, "ok@fine.example", []string{"hidden@mail.example.test"}, "Subject: hi\r\n\r\nx\r\n"); err != nil {
		t.Errorf("hidden domain refused: %v", err)
	}
	code, out = ad.do("GET", "/admin/api/messages?q=hidden", "")
	if code != 200 || out["total"].(float64) != 1 {
		t.Errorf("search = %d %v", code, out)
	}
	code, out = ad.do("GET", "/admin/api/overview?days=7", "")
	tot := out["totals"].(map[string]any)
	if code != 200 || tot["received"].(float64) != 1 || tot["rejected"].(float64) != 2 {
		t.Errorf("overview = %d %v", code, tot)
	}
	req, _ := http.NewRequest("PUT", web.URL+"/admin/api/settings", strings.NewReader("brand=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r, _ := ad.c.Do(req); r.StatusCode != 415 {
		t.Errorf("form post = %d", r.StatusCode)
	}
	other := newAdmin(t, web.URL)
	other.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	if code, _ := ad.do("POST", "/admin/api/password", `{"current":"correct-horse-battery","new":"a-much-longer-pass"}`); code != 200 {
		t.Fatalf("password change = %d", code)
	}
	if code, _ := other.do("GET", "/admin/api/settings", ""); code != 401 {
		t.Errorf("old session after password change = %d", code)
	}
	if code, _ := ad.do("GET", "/admin/api/settings", ""); code != 200 {
		t.Errorf("own session after password change = %d", code)
	}
}

func TestSetupToken(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, err := app.New(t.Context(), config.Config{Domains: []string{"d.test"}, Hostname: "d.test", TTL: time.Hour}, st)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(New(a, "test").Handler())
	defer web.Close()
	ad := newAdmin(t, web.URL)
	if _, out := ad.do("GET", "/admin/api/session", ""); out["setup_needed"] != true {
		t.Fatalf("session = %v", out)
	}
	if code, _ := ad.do("POST", "/admin/api/setup", `{"token":"guess","password":"long-enough-pass"}`); code != 403 {
		t.Errorf("wrong token = %d", code)
	}
	tok := a.Auth.SetupToken()
	if code, _ := ad.do("POST", "/admin/api/setup", `{"token":"`+tok+`","password":"long-enough-pass"}`); code != 200 {
		t.Fatalf("setup = %d", code)
	}
	if code, _ := ad.do("POST", "/admin/api/setup", `{"token":"`+tok+`","password":"another-pass-123"}`); code != 403 {
		t.Errorf("token reuse = %d", code)
	}
}

func TestKeysAndLock(t *testing.T) {
	_, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	code, out := ad.do("POST", "/admin/api/keys", `{"name":"CI","per_min":2}`)
	if code != 200 {
		t.Fatalf("create key = %d %v", code, out)
	}
	secret := out["secret"].(string)
	get := func(path, key string) int {
		req, _ := http.NewRequest("GET", web.URL+path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if code, _ := ad.do("PUT", "/admin/api/lock", `{"enabled":true}`); code != 400 {
		t.Errorf("lock without a password = %d", code)
	}
	if code, _ := ad.do("PUT", "/admin/api/lock", `{"enabled":true,"password":"team-secret"}`); code != 200 {
		t.Fatalf("lock = %d", code)
	}
	if c := get("/api/inbox/a@mail.example.test", ""); c != 401 {
		t.Errorf("locked anonymous = %d", c)
	}
	if c := get("/api/inbox/a@mail.example.test", secret); c != 200 {
		t.Errorf("key while locked = %d", c)
	}
	get("/api/inbox/a@mail.example.test", secret)
	if c := get("/api/inbox/a@mail.example.test", secret); c != 429 {
		t.Errorf("key budget = %d, want 429", c)
	}
	if c := get("/api/inbox/a@mail.example.test", "mzt_wrong"); c != 401 {
		t.Errorf("bad key while locked = %d", c)
	}
	visitor := newAdmin(t, web.URL)
	if code, _ := visitor.do("POST", "/api/unlock", `{"password":"nope"}`); code != 403 {
		t.Errorf("wrong site password = %d", code)
	}
	if code, _ := visitor.do("POST", "/api/unlock", `{"password":"team-secret"}`); code != 200 {
		t.Fatalf("unlock = %d", code)
	}
	if code, _ := visitor.do("GET", "/api/inbox/a@mail.example.test", ""); code != 200 {
		t.Errorf("unlocked visitor = %d", code)
	}
	_, list := ad.do("GET", "/admin/api/keys", "")
	id := list["keys"].([]any)[0].(map[string]any)["id"].(string)
	ad.do("DELETE", "/admin/api/keys/"+id, "")
	if c := get("/api/inbox/a@mail.example.test", secret); c != 401 {
		t.Errorf("revoked key = %d", c)
	}
}

func TestSettingsMigrationV2(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetKV(t.Context(), "settings", `{"brand":"X","random_style":"word","ttl_minutes":60}`); err != nil {
		t.Fatal(err)
	}
	a, err := app.New(t.Context(), config.Config{Domains: []string{"d.test"}, Hostname: "d.test", TTL: time.Hour, AdminPassword: "long-enough-pass"}, st)
	if err != nil {
		t.Fatal(err)
	}
	if s := a.S(); s.RandomStyle != "human" || s.Version != 2 || s.Brand != "X" {
		t.Errorf("after migration: %+v", s)
	}
}

func TestCloudflareRouting(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var workerURL, workerKey string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		ok := func(res string) { fmt.Fprintf(w, `{"success":true,"errors":[],"result":%s}`, res) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/zones" && r.Header.Get("Authorization") == "Bearer bad":
			w.WriteHeader(401)
			fmt.Fprint(w, `{"success":false,"errors":[{"code":1000,"message":"Invalid API Token"}]}`)
		case r.Method == "GET" && r.URL.Path == "/zones" && r.Header.Get("Authorization") == "Bearer other":
			if n := r.URL.Query().Get("name"); n != "" && n != "elsewhere.test" {
				ok(`[]`)
				return
			}
			ok(`[{"id":"z9","name":"elsewhere.test","account":{"id":"a9","name":"Other"}}]`)
		case r.Method == "GET" && r.URL.Path == "/zones" && (r.URL.Query().Get("name") == "example.test" || r.URL.Query().Get("name") == ""):
			ok(`[{"id":"z1","name":"example.test","account":{"id":"a1","name":"Acme"}}]`)
		case r.Method == "GET" && r.URL.Path == "/zones":
			ok(`[]`)
		case r.Method == "PUT" && r.URL.Path == "/accounts/a1/workers/scripts/mzinbox-ingest":
			_ = r.ParseMultipartForm(1 << 20)
			var meta struct{ Bindings []struct{ Name, Text string } }
			_ = json.Unmarshal([]byte(r.FormValue("metadata")), &meta)
			for _, b := range meta.Bindings {
				if b.Name == "INGEST_URL" {
					workerURL = b.Text
				} else {
					workerKey = b.Text
				}
			}
			ok(`{}`)
		case r.Method == "GET" && r.URL.Path == "/zones/z1/email/routing":
			ok(`{"enabled":false}`)
		case r.Method == "GET" && r.URL.Path == "/zones/z1/dns_records":
			ok(`[{"id":"r1","name":"box.example.test","content":"mx.old.test"}]`)
		case r.Method == "DELETE" && r.URL.Path == "/zones/z1/dns_records/r1",
			r.Method == "POST" && r.URL.Path == "/zones/z1/email/routing/dns",
			r.Method == "PUT" && r.URL.Path == "/zones/z1/email/routing/rules/catch_all":
			ok(`{}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"success":false,"errors":[{"code":1,"message":"not faked"}]}`)
		}
	}))
	defer fake.Close()
	old := cloudflare.BaseURL
	cloudflare.BaseURL = fake.URL
	defer func() { cloudflare.BaseURL = old }()

	a, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	if code, _ := ad.do("POST", "/admin/api/cloudflare/tokens", `{"token":"bad"}`); code != 400 {
		t.Errorf("invalid token = %d, want 400", code)
	}
	if code, _ := ad.do("POST", "/admin/api/cloudflare/tokens", `{"token":"other"}`); code != 200 {
		t.Fatalf("save token = %d", code)
	}
	if code, out := ad.do("POST", "/admin/api/domains", `{"name":"box.example.test","via":"cloudflare","token":"tok"}`); code != 200 {
		t.Fatalf("add via cloudflare = %d %v (calls %v)", code, out, calls)
	}
	var via string
	var tokID int64
	for _, d := range a.Domains() {
		if d.Name == "box.example.test" {
			via, tokID = d.Via, d.CFTokenID
		}
	}
	code, out := ad.do("GET", "/admin/api/cloudflare", "")
	toks, _ := out["tokens"].([]any)
	if code != 200 || len(toks) != 2 || tokID == 0 {
		t.Fatalf("pool = %d %v (domain token %d)", code, out, tokID)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), `"tok"`) || !strings.Contains(string(b), `"Acme"`) {
		t.Errorf("pool view leaks the secret or misses the account: %s", b)
	}
	if code, out := ad.do("POST", "/admin/api/domains", `{"name":"two.example.test","via":"cloudflare"}`); code != 200 {
		t.Fatalf("auto pick = %d %v", code, out)
	}
	if code, _ := ad.do("PUT", "/admin/api/domains/two.example.test/token", `{"token_id":1}`); code != 400 {
		t.Errorf("reassign to blind token = %d, want 400", code)
	}
	if code, _ := ad.do("PUT", "/admin/api/domains/two.example.test/token", fmt.Sprintf(`{"token_id":%d}`, tokID)); code != 200 {
		t.Errorf("reassign = %d", code)
	}
	if code, _ := ad.do("DELETE", fmt.Sprintf("/admin/api/cloudflare/tokens/%d", tokID), ""); code != 409 {
		t.Errorf("remove used token = %d, want 409", code)
	}
	if code, _ := ad.do("DELETE", "/admin/api/cloudflare/tokens/1", ""); code != 200 {
		t.Errorf("remove unused token = %d", code)
	}
	if via != "cloudflare" || !strings.HasSuffix(workerURL, "/api/ingest") || workerKey == "" {
		t.Fatalf("via=%q url=%q key set=%v calls=%v", via, workerURL, workerKey != "", calls)
	}
	if code, _ := ad.do("POST", "/admin/api/domains", `{"name":"other.test","via":"cloudflare"}`); code != 502 {
		t.Errorf("unknown zone = %d, want 502", code)
	}
	for _, d := range a.Domains() {
		if d.Name == "other.test" {
			t.Error("other.test stayed after a failed connect")
		}
	}

	post := func(key, rcpt string) int {
		req, _ := http.NewRequest("POST", web.URL+"/api/ingest", strings.NewReader("From: A <a@x.test>\r\nSubject: via cf\r\n\r\nYour code is 314159\r\n"))
		req.Header.Set("X-Ingest-Key", key)
		req.Header.Set("X-Mail-From", "a@x.test")
		req.Header.Set("X-Rcpt-To", rcpt)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := post("wrong", "bob@box.example.test"); c != 401 {
		t.Errorf("bad key = %d", c)
	}
	if c := post(workerKey, "bob@nowhere.test"); c != 422 {
		t.Errorf("unknown domain = %d", c)
	}
	if c := post(workerKey, "bob@box.example.test"); c != 200 {
		t.Fatalf("ingest = %d", c)
	}
	list, _ := a.Store.Inbox(t.Context(), "bob@box.example.test")
	if len(list) != 1 || list[0].Code != "314159" {
		t.Fatalf("inbox after ingest = %+v", list)
	}
}

func TestWorkerMigration(t *testing.T) {
	var calls []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		ok := func(res string) { fmt.Fprintf(w, `{"success":true,"errors":[],"result":%s}`, res) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/zones":
			ok(`[{"id":"z1","name":"example.test","account":{"id":"a1","name":"Acme"}}]`)
		case r.Method == "GET" && r.URL.Path == "/zones/z1/email/routing/rules/catch_all":
			ok(`{"actions":[{"type":"worker","value":["mztemp-ingest"]}]}`)
		default:
			ok(`{}`)
		}
	}))
	defer fake.Close()
	old := cloudflare.BaseURL
	cloudflare.BaseURL = fake.URL
	defer func() { cloudflare.BaseURL = old }()

	a, _, _ := testSetup(t)
	a.Cfg.PublicURL = "https://inbox.example.test"
	ctx := t.Context()
	id, _ := a.Store.AddCFToken(ctx, "Acme", "tok")
	_ = a.AddDomain(ctx, "box.example.test", true)
	_ = a.SetDomainVia(ctx, "box.example.test", "cloudflare", id)
	New(a, "test").MigrateWorkers(ctx)
	want := []string{"PUT /accounts/a1/workers/scripts/mzinbox-ingest", "PUT /zones/z1/email/routing/rules/catch_all", "DELETE /accounts/a1/workers/scripts/mztemp-ingest"}
	j := 0
	for _, c := range calls {
		if j < len(want) && c == want[j] {
			j++
		}
	}
	if j != len(want) {
		t.Fatalf("calls out of order or missing: %v", calls)
	}
}

func TestAttachmentPreview(t *testing.T) {
	a, web, _ := testSetup(t)
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"
	raw := "From: a@x.test\r\nTo: p@mail.example.test\r\nSubject: pics\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain\r\n\r\nhi\r\n" +
		"--B\r\nContent-Type: image/png\r\nContent-Disposition: attachment; filename=\"a.png\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(png)) + "\r\n" +
		"--B\r\nContent-Type: image/png\r\nContent-Disposition: attachment; filename=\"fake.png\"\r\n\r\n<script>alert(1)</script>\r\n--B--\r\n"
	if err := a.Deliver(t.Context(), "a@x.test", []string{"p@mail.example.test"}, []byte(raw), "test"); err != nil {
		t.Fatal(err)
	}
	list, _ := a.Store.Inbox(t.Context(), "p@mail.example.test")
	base := web.URL + "/api/inbox/p@mail.example.test/" + list[0].ID + "/file/"
	r, err := http.Get(base + "0?preview=1")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" || !strings.Contains(r.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("png preview = %d %q %q", r.StatusCode, r.Header.Get("Content-Type"), r.Header.Get("Content-Security-Policy"))
	}
	r, _ = http.Get(base + "1?preview=1")
	r.Body.Close()
	if r.StatusCode != 415 {
		t.Errorf("fake png preview = %d, want 415", r.StatusCode)
	}
}

func TestI18nLocales(t *testing.T) {
	_, web, _ := testSetup(t)
	for _, code := range []string{"en", "vi", "zh", "ja", "ko", "es", "fr", "de"} {
		var dict map[string]string
		status := getJSON(t, web.URL+"/i18n/"+code+".json", &dict)
		if status != 200 || len(dict) == 0 {
			t.Errorf("/i18n/%s.json = %d, %d keys", code, status, len(dict))
		}
	}
}
