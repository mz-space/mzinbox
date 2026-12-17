package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"mzinbox/internal/app"
	"mzinbox/internal/mailbox"
	"mzinbox/internal/store"
)

func fakeIMAP(t *testing.T, user, pass string) *imapmemserver.User {
	t.Helper()
	mem := imapmemserver.New()
	u := imapmemserver.NewUser(user, pass)
	if err := u.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(u)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	old := mailbox.IMAPDial
	mailbox.IMAPDial = func(m store.Mailbox, secret string, opts *imapclient.Options) (*imapclient.Client, error) {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		c := imapclient.New(conn, opts)
		if err := c.Login(m.Username, secret).Wait(); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("sign-in refused: %w", err)
		}
		return c, nil
	}
	t.Cleanup(func() { mailbox.IMAPDial = old })
	return u
}

func appendMsg(t *testing.T, u *imapmemserver.User, to, code string) {
	t.Helper()
	raw := "From: Shop <noreply@shop.test>\r\nTo: " + to + "\r\nSubject: code " + code + "\r\nDate: " + time.Now().Format(time.RFC1123Z) +
		"\r\n\r\nYour code is " + code + "\r\n"
	if _, err := u.Append("INBOX", strings.NewReader(raw), &imap.AppendOptions{Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func mustMailboxes(t *testing.T, a *app.App) []store.Mailbox {
	m, err := a.Store.Mailboxes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMailboxSyncAndPrivateAccess(t *testing.T) {
	u := fakeIMAP(t, "acct@gmail.com", "app-pass")
	appendMsg(t, u, "acct+shop@gmail.com", "111111")
	appendMsg(t, u, "a.c.c.t@gmail.com", "222222")
	appendMsg(t, u, "list@lists.test", "333333")

	a, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Sync.Start(ctx)

	if code, _ := ad.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"acct@gmail.com","host":"x","password":"nope"}`); code != 400 {
		t.Fatalf("bad password = %d", code)
	}
	code, out := ad.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"acct@gmail.com","host":"x","password":"app pass"}`)
	if code == 400 {
		code, out = ad.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"acct@gmail.com","host":"x","password":"app-pass"}`)
	}
	if code != 200 {
		t.Fatalf("connect = %d %v", code, out)
	}
	mbs, _ := a.Store.Mailboxes(t.Context())
	id := mbs[0].ID
	count := func() int {
		return a.Store.MailboxMessageCount(t.Context(), id)
	}
	waitFor := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if count() >= n {
				return
			}
		}
		t.Fatalf("got %d mailbox messages, want %d", count(), n)
	}
	waitFor(3)

	codes := func(j map[string]any) string {
		var out []string
		for _, m := range j["messages"].([]any) {
			out = append(out, m.(map[string]any)["code"].(string))
		}
		return strings.Join(out, ",")
	}
	if c, j := ad.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", id), ""); c != 200 || len(j["messages"].([]any)) != 3 || j["address"] != "acct@gmail.com" {
		t.Fatalf("admin inbox = %d %v", c, j)
	}
	if r, _ := http.Get(fmt.Sprintf("%s/api/me/mailboxes/%d/inbox", web.URL, id)); r.StatusCode != 401 {
		t.Errorf("unauthenticated read = %d, want 401", r.StatusCode)
	}
	if r, _ := http.Get(web.URL + "/api/inbox/acct%2Bshop@gmail.com"); r.StatusCode != 404 {
		t.Errorf("public route reached a connected mailbox: %d", r.StatusCode)
	}

	appendMsg(t, u, "acct+shop@gmail.com", "444444")
	a.Sync.Wake(id)
	waitFor(4)
	if _, j := ad.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", id), ""); !strings.Contains(codes(j), "444444") {
		t.Errorf("after new mail: %s", codes(j))
	}
	ad.do("DELETE", fmt.Sprintf("/api/me/mailboxes/%d", id), "")
	if c, _ := ad.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", id), ""); c != 404 || count() != 0 {
		t.Errorf("after delete: %d, %d messages", c, count())
	}
}

func TestMicrosoftOAuth(t *testing.T) {
	var verifier atomic.Value
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if v := r.PostForm.Get("code_verifier"); v != "" {
			verifier.Store(v)
		}
		if r.PostForm.Get("grant_type") == "refresh_token" {
			fmt.Fprint(w, `{"access_token":"at2","refresh_token":"rt2"}`)
			return
		}
		fmt.Fprintf(w, `{"access_token":"at","refresh_token":"rt","id_token":"h.%s.s"}`, b64(`{"email":"Me@Outlook.com"}`))
	}))
	defer fake.Close()
	old := mailbox.MSLoginURL
	mailbox.MSLoginURL = fake.URL
	defer func() { mailbox.MSLoginURL = old }()
	oldDial := mailbox.IMAPDial
	gotToken := make(chan string, 4)
	mailbox.IMAPDial = func(m store.Mailbox, secret string, _ *imapclient.Options) (*imapclient.Client, error) {
		gotToken <- secret
		return nil, errors.New("offline in tests")
	}
	defer func() { mailbox.IMAPDial = oldDial }()

	a, web, _ := testSetup(t)
	a.Cfg.MSClientID = "cid"
	a.OAuth = mailbox.NewOAuth(a.Cfg, a.Store)
	a.Sync = mailbox.NewSyncer(a.Store, a.OAuth, func() (int, int, int) {
		s := a.S()
		return s.TTLMinutes, s.MaxSizeMB, s.PerInbox
	})
	a.Sync.Start(t.Context())
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	_, out := ad.do("GET", "/api/me/oauth/microsoft/start", "")
	u, err := url.Parse(out["url"].(string))
	if err != nil || u.Query().Get("code_challenge") == "" || !strings.Contains(u.Query().Get("scope"), "IMAP.AccessAsUser.All") {
		t.Fatalf("auth url = %v", out)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, _ := noFollow.Get(web.URL + "/admin/oauth/microsoft?state=forged&code=c")
	if loc := r.Header.Get("Location"); !strings.Contains(loc, "oauth_error") {
		t.Fatalf("forged state redirect = %s", loc)
	}
	r, _ = noFollow.Get(web.URL + "/admin/oauth/microsoft?state=" + u.Query().Get("state") + "&code=c")
	if loc := r.Header.Get("Location"); !strings.Contains(loc, "connected=me%40outlook.com") {
		t.Fatalf("callback redirect = %s", loc)
	}
	if v, _ := verifier.Load().(string); v == "" {
		t.Error("no PKCE verifier sent")
	}
	select {
	case tok := <-gotToken:
		if tok != "at2" {
			t.Errorf("imap signed in with %q", tok)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no IMAP session started")
	}
	m, err := a.Store.Mailbox(t.Context(), 1)
	if err != nil || m.Kind != "outlook" || m.Secret != "rt2" || m.Host != "outlook.office365.com" || m.Email != "me@outlook.com" {
		t.Fatalf("mailbox = %+v %v", m, err)
	}
}

func TestMailboxIsolation(t *testing.T) {
	u := fakeIMAP(t, "shared@gmail.com", "pw")
	appendMsg(t, u, "shared@gmail.com", "777777")
	a, web, _ := testSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Sync.Start(ctx)

	signup := func(email string) *adminClient {
		c := newAdmin(t, web.URL)
		if code, out := c.do("POST", "/api/auth/signup", fmt.Sprintf(`{"email":%q,"password":"correct-horse-7"}`, email)); code != 200 {
			t.Fatalf("signup %s = %d %v", email, code, out)
		}
		return c
	}
	u1, u2 := signup("a@example.com"), signup("b@example.com")
	connect := func(c *adminClient) int {
		code, out := c.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"shared@gmail.com","host":"x","password":"pw"}`)
		if code != 200 {
			t.Fatalf("connect = %d %v", code, out)
		}
		mbs := out["mailboxes"].([]any)
		return int(mbs[len(mbs)-1].(map[string]any)["id"].(float64))
	}
	ida, idb := connect(u1), connect(u2)
	if ida == idb {
		t.Fatal("two users share one mailbox row")
	}
	if _, out := u1.do("GET", "/api/me/mailboxes", ""); len(out["mailboxes"].([]any)) != 1 {
		t.Errorf("u1 sees %v", out["mailboxes"])
	}
	for _, req := range [][2]string{
		{"GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", ida)},
		{"PATCH", fmt.Sprintf("/api/me/mailboxes/%d", ida)},
		{"POST", fmt.Sprintf("/api/me/mailboxes/%d/sync", ida)},
		{"DELETE", fmt.Sprintf("/api/me/mailboxes/%d", ida)},
	} {
		if c, _ := u2.do(req[0], req[1], `{"label":"x"}`); c != 404 {
			t.Errorf("u2 %s %s = %d, want 404", req[0], req[1], c)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, out := u1.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", ida), ""); len(out["messages"].([]any)) == 1 {
			break
		}
	}
	if c, out := u1.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", ida), ""); c != 200 || len(out["messages"].([]any)) != 1 {
		t.Fatalf("u1 inbox = %d %v", c, out)
	}
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	if c, _ := ad.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", ida), ""); c != 404 {
		t.Errorf("admin read a user's mailbox: %d", c)
	}
	_, set := ad.do("GET", "/admin/api/settings", "")
	set["mailboxes_per_user"] = 1
	ad.do("PUT", "/admin/api/settings", mustJSON(set))
	if c, _ := u1.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"other@gmail.com","host":"x","password":"pw"}`); c != 403 {
		t.Errorf("over the limit = %d", c)
	}
	if c, _ := u1.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"shared@gmail.com","host":"x","password":"pw"}`); c != 200 {
		t.Errorf("reconnect at limit = %d", c)
	}
	_, list := ad.do("GET", "/admin/api/users", "")
	var bid int
	for _, x := range list["users"].([]any) {
		if x.(map[string]any)["email"] == "b@example.com" {
			bid = int(x.(map[string]any)["id"].(float64))
		}
	}
	ad.do("DELETE", fmt.Sprintf("/admin/api/users/%d", bid), "")
	if n := a.Store.MailboxCount(t.Context(), int64(bid)); n != 0 {
		t.Errorf("deleted user still has %d mailboxes", n)
	}
}

func TestImportOAuth(t *testing.T) {
	var gotG, gotM url.Values
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotG = r.PostForm
		fmt.Fprint(w, `{"access_token":"gmail-at"}`)
	}))
	defer g.Close()
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotM = r.PostForm
		fmt.Fprint(w, `{"access_token":"ms-at","refresh_token":"ms-rt2"}`)
	}))
	defer m.Close()
	oldG, oldM := mailbox.GoogleTokenURL, mailbox.MSLoginURL
	mailbox.GoogleTokenURL, mailbox.MSLoginURL = g.URL, m.URL
	defer func() { mailbox.GoogleTokenURL, mailbox.MSLoginURL = oldG, oldM }()

	gu := fakeIMAP(t, "gm@gmail.com", "gmail-at")
	appendMsg(t, gu, "gm+shop@gmail.com", "123123")
	a, web, _ := testSetup(t)
	a.Sync.Start(t.Context())
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)

	text := "gm@gmail.com cid-g.apps.googleusercontent.com GOCSPX-s 1//04refreshlongtokenvalue\n" +
		"ms@outlook.com aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee M.verylongrefreshtokenvaluethatkeepsgoing0123456789"
	code, out := ad.do("POST", "/api/me/mailboxes/import", mustJSON(map[string]string{"text": text}))
	if code != 200 {
		t.Fatalf("import = %d %v", code, out)
	}
	if gotG.Get("client_id") != "cid-g.apps.googleusercontent.com" || gotG.Get("client_secret") != "GOCSPX-s" || gotG.Get("refresh_token") != "1//04refreshlongtokenvalue" {
		t.Errorf("gmail refresh form: %v", gotG)
	}
	if gotM.Get("client_id") != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Errorf("ms refresh form: %v", gotM)
	}
	var found bool
	for _, mb := range mustMailboxes(t, a) {
		if mb.Email == "gm@gmail.com" {
			found = true
			if mb.Auth != "oauth" || mb.ClientID != "cid-g.apps.googleusercontent.com" {
				t.Errorf("stored gmail = %+v", mb)
			}
		}
	}
	if !found {
		t.Error("gmail mailbox not imported")
	}
}

func TestMZPanelConnectAndDisconnect(t *testing.T) {
	const goodTok = "mzp_valid_token_999"
	raw := "From: Billing <billing@vendor.test>\r\nTo: ops@fleet.example\r\nSubject: Code\r\nDate: " +
		time.Now().UTC().Format(time.RFC1123Z) + "\r\n\r\nYour code is 818181\r\n"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+goodTok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		switch {
		case r.URL.Path == "/v1/servers/mail/all":
			_, _ = w.Write([]byte(`{
				"servers": [{
					"server_id": "srv-1",
					"server_name": "Prod EU",
					"is_online": true,
					"domains": ["fleet.example"],
					"mailboxes": [
						{"kind": "user", "address": "ops@fleet.example", "name": "Ops", "status": "active"},
						{"kind": "shared", "address": "team@fleet.example", "name": "Team", "status": "active"}
					]
				}]
			}`))
		case strings.HasSuffix(r.URL.Path, "/ops@fleet.example/messages"):
			if r.URL.Query().Get("since") != "" {
				_, _ = w.Write([]byte(`{"messages":[],"total":1,"uid_validity":1,"uid_next":2}`))
				return
			}
			_, _ = fmt.Fprintf(w, `{"messages":[{"uid":1,"date":%q}],"total":1,"uid_validity":1,"uid_next":2}`, time.Now().UTC().Format(time.RFC3339))
		case strings.HasSuffix(r.URL.Path, "/ops@fleet.example/messages/1"):
			_, _ = fmt.Fprintf(w, `{"raw_b64":%q}`, base64.StdEncoding.EncodeToString([]byte(raw)))
		case strings.HasSuffix(r.URL.Path, "/team@fleet.example/messages"):
			_, _ = w.Write([]byte(`{"messages":[],"total":0,"uid_validity":1,"uid_next":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()

	a, web, _ := testSetup(t)
	a.Sync.SetMZPanelPoll(50 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Sync.Start(ctx)

	// Configure mailboxes_per_user = 2 as admin.
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	_, set := ad.do("GET", "/admin/api/settings", "")
	set["mailboxes_per_user"] = 2
	ad.do("PUT", "/admin/api/settings", mustJSON(set))

	// Sign up regular user.
	u := newAdmin(t, web.URL)
	if code, out := u.do("POST", "/api/auth/signup", `{"email":"mzuser@example.com","password":"correct-horse-9"}`); code != 200 {
		t.Fatalf("signup = %d %v", code, out)
	}

	// Non-HTTPS non-localhost URL must be rejected.
	if code, _ := u.do("POST", "/api/me/mailboxes/mzpanel/discover", `{"token":"x","base_url":"http://api.mzpanel.com"}`); code != 400 {
		t.Errorf("non-https base_url = %d, want 400", code)
	}
	// Bad token must return 400 (never 401 so UI does not log the user out).
	if code, _ := u.do("POST", "/api/me/mailboxes/mzpanel/discover", mustJSON(map[string]string{"token": "wrong", "base_url": fake.URL})); code != 400 {
		t.Errorf("bad token discover = %d, want 400", code)
	}
	// Valid discover returns grouped servers & mailboxes.
	code, disc := u.do("POST", "/api/me/mailboxes/mzpanel/discover", mustJSON(map[string]string{"token": goodTok, "base_url": fake.URL}))
	if code != 200 || len(disc["servers"].([]any)) != 1 {
		t.Fatalf("discover = %d %v", code, disc)
	}

	// Trying to add 3 mailboxes when limit is 2 must return 403.
	overBody := mustJSON(map[string]any{
		"token": goodTok, "base_url": fake.URL,
		"mailboxes": []map[string]string{
			{"server_id": "srv-1", "server_name": "Prod EU", "address": "ops@fleet.example", "name": "Ops"},
			{"server_id": "srv-1", "server_name": "Prod EU", "address": "team@fleet.example", "name": "Team"},
			{"server_id": "srv-1", "server_name": "Prod EU", "address": "extra@fleet.example", "name": "Extra"},
		},
	})
	if code, _ := u.do("POST", "/api/me/mailboxes/mzpanel", overBody); code != 403 {
		t.Fatalf("over mailboxes_per_user limit = %d, want 403", code)
	}

	// Connect both discovered mailboxes; they should share ONE stored token.
	addBody := mustJSON(map[string]any{
		"token": goodTok, "base_url": fake.URL,
		"mailboxes": []map[string]string{
			{"server_id": "srv-1", "server_name": "Prod EU", "address": "ops@fleet.example", "name": "Ops"},
			{"server_id": "srv-1", "server_name": "Prod EU", "address": "team@fleet.example", "name": "Team"},
		},
	})
	code, out := u.do("POST", "/api/me/mailboxes/mzpanel", addBody)
	if code != 200 || len(out["mailboxes"].([]any)) != 2 {
		t.Fatalf("connect mzpanel = %d %v", code, out)
	}
	mbs := mustMailboxes(t, a)
	if len(mbs) != 2 || mbs[0].Kind != "mzpanel" || mbs[0].ServerName != "Prod EU" || mbs[0].Secret != "" {
		t.Fatalf("stored mailboxes = %+v", mbs)
	}
	if mbs[0].MZPanelTokenID == 0 || mbs[0].MZPanelTokenID != mbs[1].MZPanelTokenID {
		t.Fatalf("mailboxes do not share one token: %d vs %d", mbs[0].MZPanelTokenID, mbs[1].MZPanelTokenID)
	}
	ownerID := mbs[0].OwnerID
	if n := a.Store.MZPanelTokenCount(t.Context(), ownerID); n != 1 {
		t.Fatalf("MZPanelTokenCount = %d, want 1", n)
	}

	// Reconnecting already-connected addresses at the limit must succeed (UNIQUE(owner_id,email)).
	if code, _ := u.do("POST", "/api/me/mailboxes/mzpanel", addBody); code != 200 {
		t.Fatalf("reconnect at limit = %d, want 200", code)
	}

	// Wait for ops@fleet.example to sync its message.
	var opsID, teamID int64
	for _, m := range mustMailboxes(t, a) {
		if m.Email == "ops@fleet.example" {
			opsID = m.ID
		} else {
			teamID = m.ID
		}
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if a.Store.MailboxMessageCount(t.Context(), opsID) == 1 {
			break
		}
	}
	if c, inbox := u.do("GET", fmt.Sprintf("/api/me/mailboxes/%d/inbox", opsID), ""); c != 200 || len(inbox["messages"].([]any)) != 1 {
		t.Fatalf("ops inbox = %d %v", c, inbox)
	}
	if r, _ := http.Get(web.URL + "/api/inbox/ops@fleet.example"); r.StatusCode != 404 {
		t.Errorf("public route reached MZPanel mailbox: %d", r.StatusCode)
	}

	// Disconnect 1st mailbox: token must remain because 2nd mailbox still uses it.
	if code, _ := u.do("DELETE", fmt.Sprintf("/api/me/mailboxes/%d", opsID), ""); code != 200 {
		t.Fatalf("delete 1st = %d", code)
	}
	if n := a.Store.MZPanelTokenCount(t.Context(), ownerID); n != 1 {
		t.Errorf("token removed while still used: count=%d", n)
	}
	// Disconnect 2nd mailbox: token must now be deleted.
	if code, _ := u.do("DELETE", fmt.Sprintf("/api/me/mailboxes/%d", teamID), ""); code != 200 {
		t.Fatalf("delete 2nd = %d", code)
	}
	if n := a.Store.MZPanelTokenCount(t.Context(), ownerID); n != 0 {
		t.Errorf("unused token not removed: count=%d", n)
	}
}

func TestBulkMailboxesDryRunAndConnect(t *testing.T) {
	// Multi-user fake IMAP server allowing two valid accounts and rejecting bad passwords.
	mem := imapmemserver.New()
	for _, acct := range [][2]string{
		{"one@example.com", "pass-one"},
		{"two@example.com", "pass-two"},
		{"three@example.com", "pass-three"},
		{"gm@gmail.com", "abcdefghijklmnop"},
	} {
		u := imapmemserver.NewUser(acct[0], acct[1])
		if err := u.Create("INBOX", nil); err != nil {
			t.Fatal(err)
		}
		mem.AddUser(u)
	}
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIMAP4rev2: {}},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	oldDial := mailbox.IMAPDial
	mailbox.IMAPDial = func(m store.Mailbox, secret string, opts *imapclient.Options) (*imapclient.Client, error) {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		c := imapclient.New(conn, opts)
		if err := c.Login(m.Username, secret).Wait(); err != nil {
			_ = c.Close()
			return nil, fmt.Errorf("sign-in refused: %w", err)
		}
		return c, nil
	}
	t.Cleanup(func() { mailbox.IMAPDial = oldDial })

	a, web, _ := testSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Sync.Start(ctx)

	// Admin sets mailboxes_per_user = 2.
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	_, set := ad.do("GET", "/admin/api/settings", "")
	set["mailboxes_per_user"] = 2
	ad.do("PUT", "/admin/api/settings", mustJSON(set))

	// Unauthenticated request must return 401.
	if resp, _ := http.Post(web.URL+"/api/me/mailboxes/bulk", "application/json", strings.NewReader(`{"text":"gm@gmail.com:abcdefghijklmnop","dry_run":true}`)); resp.StatusCode != 401 {
		t.Fatalf("unauthenticated bulk = %d, want 401", resp.StatusCode)
	}

	// Sign up regular user.
	u1 := newAdmin(t, web.URL)
	if code, out := u1.do("POST", "/api/auth/signup", `{"email":"bulk1@example.com","password":"correct-horse-11"}`); code != 200 {
		t.Fatalf("signup u1 = %d %v", code, out)
	}
	// Pre-connect one@example.com so it triggers already-connected duplicate.
	if code, out := u1.do("POST", "/api/me/mailboxes", `{"kind":"imap","email":"one@example.com","host":"imap.example.com","password":"pass-one"}`); code != 200 {
		t.Fatalf("seed connect = %d %v", code, out)
	}

	// Remaining room is 1 (limit 2, 1 already connected).
	const mzpSecret = "mzp_super_secret_token_xyz"
	bulkInput := strings.Join([]string{
		"# comment line",
		"one@example.com|pass-one|imap.example.com:993",
		"two@example.com|pass-two|imap.example.com:993",
		"two@example.com|pass-two|imap.example.com:993",
		"three@example.com|pass-three|imap.example.com:993",
		"not-a-valid-line",
		mzpSecret,
	}, "\n")

	// Dry run preview must NOT save anything, must detect every state, and must NOT leak mzpSecret.
	code, dry := u1.do("POST", "/api/me/mailboxes/bulk", mustJSON(map[string]any{"text": bulkInput, "dry_run": true}))
	if code != 200 {
		t.Fatalf("dry_run = %d %v", code, dry)
	}
	if strings.Contains(mustJSON(dry), mzpSecret) {
		t.Fatal("dry_run response leaked MZPanel secret token")
	}
	if int(dry["valid"].(float64)) != 1 || int(dry["duplicates"].(float64)) != 2 || int(dry["limit_exceeded"].(float64)) != 1 || int(dry["invalid"].(float64)) != 1 || int(dry["mzpanel"].(float64)) != 1 {
		t.Fatalf("unexpected dry_run counts: %v", dry)
	}
	results := dry["results"].([]any)
	wantStatuses := []string{"duplicate", "valid", "duplicate", "limit_exceeded", "invalid", "mzpanel_pick"}
	if len(results) != len(wantStatuses) {
		t.Fatalf("got %d results, want %d: %v", len(results), len(wantStatuses), results)
	}
	for i, ws := range wantStatuses {
		r := results[i].(map[string]any)
		if r["status"] != ws {
			t.Errorf("result[%d] status = %v, want %q (%v)", i, r["status"], ws, r)
		}
	}
	if got := a.Store.MailboxCount(t.Context(), mustMailboxes(t, a)[0].OwnerID); got != 1 {
		t.Fatalf("dry_run modified DB: mailbox count = %d, want 1", got)
	}

	// Execute live bulk import: two@example.com connects, duplicates/over-limit/invalid skipped.
	code, live := u1.do("POST", "/api/me/mailboxes/bulk", mustJSON(map[string]any{"text": bulkInput, "dry_run": false}))
	if code != 200 {
		t.Fatalf("live bulk = %d %v", code, live)
	}
	if int(live["added"].(float64)) != 1 {
		t.Fatalf("live added = %v, want 1 (%v)", live["added"], live)
	}
	if len(live["mailboxes"].([]any)) != 2 {
		t.Fatalf("mailboxes after bulk = %d, want 2", len(live["mailboxes"].([]any)))
	}

	// A second user has their own isolated ownership & limits and can bulk import the same addresses.
	u2 := newAdmin(t, web.URL)
	if code, out := u2.do("POST", "/api/auth/signup", `{"email":"bulk2@example.com","password":"correct-horse-22"}`); code != 200 {
		t.Fatalf("signup u2 = %d %v", code, out)
	}
	u2Input := "gm@gmail.com:abcdefghijklmnop\nthree@example.com|wrong-pass|imap.example.com:993\ntwo@example.com|pass-two|imap.example.com:993"
	code, out2 := u2.do("POST", "/api/me/mailboxes/bulk", mustJSON(map[string]any{"text": u2Input, "dry_run": false}))
	if code != 200 {
		t.Fatalf("u2 bulk = %d %v", code, out2)
	}
	// gm succeeds (1), three fails auth (doesn't consume a slot!), two succeeds (2).
	if int(out2["added"].(float64)) != 2 || int(out2["failed"].(float64)) != 1 {
		t.Fatalf("u2 bulk counts = added:%v failed:%v (%v)", out2["added"], out2["failed"], out2)
	}
}

func TestMailboxGroupsTagsUnifiedInboxAndDefault(t *testing.T) {
	a, web, _ := testSetup(t)
	u1 := newAdmin(t, web.URL)
	if code, out := u1.do("POST", "/api/auth/signup", `{"email":"u1@example.com","password":"correct-horse-11"}`); code != 200 {
		t.Fatalf("signup u1 = %d %v", code, out)
	}
	u2 := newAdmin(t, web.URL)
	if code, out := u2.do("POST", "/api/auth/signup", `{"email":"u2@example.com","password":"correct-horse-22"}`); code != 200 {
		t.Fatalf("signup u2 = %d %v", code, out)
	}
	user1, _ := a.Store.UserByEmail(t.Context(), "u1@example.com")
	user2, _ := a.Store.UserByEmail(t.Context(), "u2@example.com")

	// Default private_default must be "all".
	if user1.PrivateDefault != "all" {
		t.Fatalf("initial private_default = %q, want all", user1.PrivateDefault)
	}

	// Seed 3 mailboxes for u1 (2 in Ads, 1 ungrouped) and 1 for u2.
	mb1, _ := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user1.ID, Kind: "gmail", Email: "ads1@gmail.com", Label: "FB #1", Group: "Ads", Tags: []string{"vip", "2fa"}, Host: "imap.gmail.com", Port: 993, Username: "ads1@gmail.com", Secret: "x",
	})
	mb2, _ := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user1.ID, Kind: "outlook", Email: "ads2@outlook.com", Label: "FB #2", Group: "Ads", Tags: []string{"2fa"}, Host: "outlook.office365.com", Port: 993, Username: "ads2@outlook.com", Secret: "x",
	})
	mb3, _ := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user1.ID, Kind: "imap", Email: "personal@custom.test", Label: "Home", Host: "imap.custom.test", Port: 993, Username: "personal@custom.test", Secret: "x",
	})
	mbOther, _ := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user2.ID, Kind: "gmail", Email: "secret@gmail.com", Group: "Ads", Tags: []string{"vip"}, Host: "imap.gmail.com", Port: 993, Username: "secret@gmail.com", Secret: "x",
	})

	// Seed messages across those mailboxes.
	for _, tc := range []struct {
		rcpt string
		msg  *store.Message
	}{
		{"ads1@gmail.com", &store.Message{Summary: store.Summary{From: "Meta <noreply@meta.com>", Subject: "Login code", Snippet: "Use 654321", Code: "654321"}, Raw: []byte("raw"), MailboxID: mb1}},
		{"ads2@outlook.com", &store.Message{Summary: store.Summary{From: "Stripe <hi@stripe.com>", Subject: "Invoice ready", Snippet: "Monthly statement"}, Raw: []byte("raw"), MailboxID: mb2}},
		{"personal@custom.test", &store.Message{Summary: store.Summary{From: "Notion <notify@notion.so>", Subject: "Confirm email", Link: "https://notion.so/confirm?t=1"}, Raw: []byte("raw"), MailboxID: mb3}},
		{"secret@gmail.com", &store.Message{Summary: store.Summary{From: "Bank <sec@bank.test>", Subject: "Private u2", Code: "999999"}, Raw: []byte("raw"), MailboxID: mbOther}},
	} {
		if _, err := a.Store.Save(t.Context(), tc.rcpt, tc.msg, 50); err != nil {
			t.Fatalf("seed save %s: %v", tc.rcpt, err)
		}
	}

	// GET /api/me/mailboxes returns groups and tags facets.
	code, list := u1.do("GET", "/api/me/mailboxes", "")
	if code != 200 || len(list["groups"].([]any)) != 1 || len(list["tags"].([]any)) != 2 {
		t.Fatalf("mailboxes facets = %d %v", code, list)
	}

	// Unified inbox: all -> 3 messages (strictly isolated from u2).
	code, all := u1.do("GET", "/api/me/inbox", "")
	if code != 200 || len(all["messages"].([]any)) != 3 {
		t.Fatalf("unified all = %d %v", code, all)
	}
	// Group filter: Ads -> 2 messages; __ungrouped__ -> 1 message.
	code, ads := u1.do("GET", "/api/me/inbox?group=Ads", "")
	if code != 200 || len(ads["messages"].([]any)) != 2 {
		t.Fatalf("unified group=Ads = %d %v", code, ads)
	}
	code, ung := u1.do("GET", "/api/me/inbox?group=__ungrouped__", "")
	if code != 200 || len(ung["messages"].([]any)) != 1 {
		t.Fatalf("unified ungrouped = %d %v", code, ung)
	}
	// Tag filter: vip -> 1 message; 2fa -> 2 messages.
	code, vip := u1.do("GET", "/api/me/inbox?tag=vip", "")
	if code != 200 || len(vip["messages"].([]any)) != 1 {
		t.Fatalf("unified tag=vip = %d %v", code, vip)
	}
	// Search q by OTP code, label, or email.
	code, qRes := u1.do("GET", "/api/me/inbox?q=654321", "")
	if code != 200 || len(qRes["messages"].([]any)) != 1 {
		t.Fatalf("unified q=654321 = %d %v", code, qRes)
	}
	// has_code=1 -> 2 messages (OTP on mb1 + Link on mb3).
	code, hc := u1.do("GET", "/api/me/inbox?has_code=1", "")
	if code != 200 || len(hc["messages"].([]any)) != 2 {
		t.Fatalf("unified has_code=1 = %d %v", code, hc)
	}
	// Single mailbox filter.
	code, one := u1.do("GET", fmt.Sprintf("/api/me/inbox?mailbox_id=%d", mb2), "")
	if code != 200 || len(one["messages"].([]any)) != 1 {
		t.Fatalf("unified mailbox_id = %d %v", code, one)
	}
	// User 1 cannot access User 2's mailbox.
	if code, _ := u1.do("GET", fmt.Sprintf("/api/me/inbox?mailbox_id=%d", mbOther), ""); code != 404 {
		t.Fatalf("cross-user mailbox_id = %d, want 404", code)
	}

	// Bulk action: add tag + set group; cross-user ID must be ignored.
	code, bulk := u1.do("POST", "/api/me/mailboxes/bulk-action", mustJSON(map[string]any{
		"ids": []int64{mb3, mbOther}, "action": "group", "group": "Personal",
	}))
	if code != 200 || int(bulk["affected"].(float64)) != 1 {
		t.Fatalf("bulk-action group = %d %v", code, bulk)
	}
	code, bulkTag := u1.do("POST", "/api/me/mailboxes/bulk-action", mustJSON(map[string]any{
		"ids": []int64{mb1, mb2}, "action": "add_tags", "tags": []string{"us", "VIP"},
	}))
	if code != 200 || int(bulkTag["affected"].(float64)) != 2 {
		t.Fatalf("bulk-action add_tags = %d %v", code, bulkTag)
	}

	// User default private inbox setting + group rename syncs private_default.
	code, meRes := u1.do("PATCH", "/api/me", `{"private_default":"group:Ads"}`)
	if code != 200 || meRes["user"].(map[string]any)["private_default"] != "group:Ads" {
		t.Fatalf("PATCH /api/me private_default = %d %v", code, meRes)
	}
	if code, _ := u1.do("PATCH", "/api/me/mailboxes/groups", `{"from":"Ads","to":"Marketing"}`); code != 200 {
		t.Fatalf("rename group = %d", code)
	}
	user1After, _ := a.Store.UserByID(t.Context(), user1.ID)
	if user1After.PrivateDefault != "group:Marketing" {
		t.Fatalf("private_default after group rename = %q, want group:Marketing", user1After.PrivateDefault)
	}
}

func TestMailboxGroupAndTagMetadataCRUD(t *testing.T) {
	a, web, _ := testSetup(t)
	u1 := newAdmin(t, web.URL)
	if code, out := u1.do("POST", "/api/auth/signup", `{"email":"meta1@example.com","password":"correct-horse-11"}`); code != 200 {
		t.Fatalf("signup u1 = %d %v", code, out)
	}
	u2 := newAdmin(t, web.URL)
	if code, out := u2.do("POST", "/api/auth/signup", `{"email":"meta2@example.com","password":"correct-horse-22"}`); code != 200 {
		t.Fatalf("signup u2 = %d %v", code, out)
	}
	user1, _ := a.Store.UserByEmail(t.Context(), "meta1@example.com")

	// 1. Pre-create empty group with custom icon + color, and empty tag with custom color.
	code, out := u1.do("POST", "/api/me/mailboxes/groups", `{"name":"Campaigns","color":"#ec4899","icon":"megaphone"}`)
	if code != 200 {
		t.Fatalf("POST group = %d %v", code, out)
	}
	code, out = u1.do("POST", "/api/me/mailboxes/tags", `{"name":"#Urgent","color":"#ef4444"}`)
	if code != 200 {
		t.Fatalf("POST tag = %d %v", code, out)
	}

	// Verify GET /api/me/mailboxes returns the empty group & tag with metadata, and u2 sees neither.
	code, list1 := u1.do("GET", "/api/me/mailboxes", "")
	if code != 200 {
		t.Fatalf("GET mailboxes u1 = %d", code)
	}
	grps := list1["groups"].([]any)
	tgs := list1["tags"].([]any)
	if len(grps) != 1 || len(tgs) != 1 {
		t.Fatalf("u1 facets = groups:%v tags:%v", grps, tgs)
	}
	g0 := grps[0].(map[string]any)
	if g0["name"] != "Campaigns" || g0["color"] != "#ec4899" || g0["icon"] != "megaphone" || int(g0["count"].(float64)) != 0 {
		t.Fatalf("unexpected group meta: %v", g0)
	}
	t0 := tgs[0].(map[string]any)
	if t0["name"] != "urgent" || t0["color"] != "#ef4444" || int(t0["count"].(float64)) != 0 {
		t.Fatalf("unexpected tag meta: %v", t0)
	}
	code, list2 := u2.do("GET", "/api/me/mailboxes", "")
	if code != 200 || len(list2["groups"].([]any)) != 0 || len(list2["tags"].([]any)) != 0 {
		t.Fatalf("u2 leaked facets: %d %v", code, list2)
	}

	// 2. Seed a mailbox using that group and tag, set private_default to group:Campaigns.
	mbID, err := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user1.ID, Kind: "imap", Email: "promo@example.com", Group: "Campaigns", Tags: []string{"urgent", "us"},
		Host: "imap.example.com", Port: 993, Username: "promo@example.com", Secret: "x",
	})
	if err != nil {
		t.Fatalf("save mailbox: %v", err)
	}
	if code, _ := u1.do("PATCH", "/api/me", `{"private_default":"group:Campaigns"}`); code != 200 {
		t.Fatalf("set private_default group = %d", code)
	}

	// 3. Rename + recolor + re-icon group -> mailbox + metadata + private_default stay in sync.
	code, out = u1.do("PATCH", "/api/me/mailboxes/groups", `{"from":"Campaigns","to":"Growth","color":"#10b981","icon":"briefcase"}`)
	if code != 200 {
		t.Fatalf("PATCH group = %d %v", code, out)
	}
	mb, _ := a.Store.MailboxOf(t.Context(), user1.ID, mbID)
	if mb.Group != "Growth" {
		t.Fatalf("mailbox group = %q, want Growth", mb.Group)
	}
	u1After, _ := a.Store.UserByID(t.Context(), user1.ID)
	if u1After.PrivateDefault != "group:Growth" {
		t.Fatalf("private_default = %q, want group:Growth", u1After.PrivateDefault)
	}
	// Delete group -> clears mailbox group and resets private_default to "all".
	// First ensure u2 deleting "Growth" does not affect u1.
	if code, _ := u2.do("DELETE", "/api/me/mailboxes/groups/Growth", ""); code != 200 {
		t.Fatalf("u2 DELETE group = %d", code)
	}
	mb, _ = a.Store.MailboxOf(t.Context(), user1.ID, mbID)
	if mb.Group != "Growth" {
		t.Fatalf("u2 deleted u1's group!")
	}
	if code, _ := u1.do("DELETE", "/api/me/mailboxes/groups/Growth", ""); code != 200 {
		t.Fatalf("u1 DELETE group = %d", code)
	}
	mb, _ = a.Store.MailboxOf(t.Context(), user1.ID, mbID)
	if mb.Group != "" {
		t.Fatalf("mailbox group after delete = %q, want empty", mb.Group)
	}
	u1After, _ = a.Store.UserByID(t.Context(), user1.ID)
	if u1After.PrivateDefault != "all" {
		t.Fatalf("private_default after group delete = %q, want all", u1After.PrivateDefault)
	}

	// 4. Tag rename + color update + delete + private_default sync.
	if code, _ := u1.do("PATCH", "/api/me", `{"private_default":"tag:urgent"}`); code != 200 {
		t.Fatalf("set private_default tag = %d", code)
	}
	code, out = u1.do("PATCH", "/api/me/mailboxes/tags", `{"from":"urgent","to":"priority","color":"#f59e0b"}`)
	if code != 200 {
		t.Fatalf("PATCH tag = %d %v", code, out)
	}
	mb, _ = a.Store.MailboxOf(t.Context(), user1.ID, mbID)
	if strings.Join(mb.Tags, ",") != "priority,us" {
		t.Fatalf("mailbox tags after rename = %v, want [priority us]", mb.Tags)
	}
	u1After, _ = a.Store.UserByID(t.Context(), user1.ID)
	if u1After.PrivateDefault != "tag:priority" {
		t.Fatalf("private_default after tag rename = %q, want tag:priority", u1After.PrivateDefault)
	}
	if code, _ := u1.do("DELETE", "/api/me/mailboxes/tags/priority", ""); code != 200 {
		t.Fatalf("DELETE tag = %d", code)
	}
	mb, _ = a.Store.MailboxOf(t.Context(), user1.ID, mbID)
	if strings.Join(mb.Tags, ",") != "us" {
		t.Fatalf("mailbox tags after delete = %v, want [us]", mb.Tags)
	}
	u1After, _ = a.Store.UserByID(t.Context(), user1.ID)
	if u1After.PrivateDefault != "all" {
		t.Fatalf("private_default after tag delete = %q, want all", u1After.PrivateDefault)
	}
}
