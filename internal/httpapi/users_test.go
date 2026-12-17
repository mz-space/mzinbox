package httpapi

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mzinbox/internal/app"
	"mzinbox/internal/config"
	"mzinbox/internal/store"
)

func TestSignupLoginRecover(t *testing.T) {
	_, web, _ := testSetup(t)
	u := newAdmin(t, web.URL)

	code, out := u.do("POST", "/api/auth/signup", `{"email":"Ann@Example.com","password":"short"}`)
	if code != 400 {
		t.Fatalf("short password = %d", code)
	}
	code, out = u.do("POST", "/api/auth/signup", `{"email":"Ann@Example.com","name":"Ann","password":"correct-horse-1"}`)
	if code != 200 {
		t.Fatalf("signup = %d %v", code, out)
	}
	codes, _ := out["recovery_codes"].([]any)
	if len(codes) != 10 || out["user"].(map[string]any)["email"] != "ann@example.com" || out["user"].(map[string]any)["role"] != "user" {
		t.Fatalf("signup out = %v", out)
	}
	if c, _ := u.do("POST", "/api/auth/signup", `{"email":"ann@example.com","password":"correct-horse-1"}`); c != 409 {
		t.Errorf("duplicate email = %d", c)
	}
	if _, me := u.do("GET", "/api/me", ""); me["user"] == nil {
		t.Fatalf("not signed in after signup: %v", me)
	}
	if c, _ := u.do("GET", "/admin/api/users", ""); c != 401 {
		t.Errorf("user reached admin API: %d", c)
	}
	if c, _ := u.do("POST", "/admin/api/login", `{"email":"ann@example.com","password":"correct-horse-1"}`); c != 403 {
		t.Errorf("user signed in to admin: %d", c)
	}

	v := newAdmin(t, web.URL)
	if c, _ := v.do("POST", "/api/auth/login", `{"email":"ann@example.com","password":"nope-nope-nope"}`); c != 403 {
		t.Errorf("wrong password = %d", c)
	}
	if c, _ := v.do("POST", "/api/auth/login", `{"email":"ANN@example.com","password":"correct-horse-1"}`); c != 200 {
		t.Fatalf("login = %d", c)
	}

	rc := codes[0].(string)
	w := newAdmin(t, web.URL)
	body := fmt.Sprintf(`{"email":"ann@example.com","code":%q,"password":"brand-new-pass-1"}`, rc)
	if c, o := w.do("POST", "/api/auth/recover", body); c != 200 || o["recovery_left"].(float64) != 9 {
		t.Fatalf("recover = %d %v", c, o)
	}
	if c, _ := w.do("POST", "/api/auth/recover", body); c != 403 {
		t.Errorf("recovery code reused = %d", c)
	}
	if _, me := v.do("GET", "/api/me", ""); me["user"] != nil {
		t.Errorf("old session still valid after password reset")
	}
	if c, _ := v.do("POST", "/api/auth/login", `{"email":"ann@example.com","password":"brand-new-pass-1"}`); c != 200 {
		t.Errorf("login with new password = %d", c)
	}
}

func TestAdminManagesUsers(t *testing.T) {
	_, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	if c, _ := ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`); c != 200 {
		t.Fatalf("admin login (password only) = %d", c)
	}
	u := newAdmin(t, web.URL)
	_, out := u.do("POST", "/api/auth/signup", `{"email":"bob@example.com","password":"correct-horse-2"}`)
	bob := int(out["user"].(map[string]any)["id"].(float64))

	_, list := ad.do("GET", "/admin/api/users", "")
	if n := len(list["users"].([]any)); n != 2 {
		t.Fatalf("users = %d", n)
	}
	me := int(list["me"].(float64))
	if c, _ := ad.do("PATCH", fmt.Sprintf("/admin/api/users/%d", me), `{"status":"disabled"}`); c != 400 {
		t.Errorf("disable self = %d", c)
	}
	if c, _ := ad.do("DELETE", fmt.Sprintf("/admin/api/users/%d", me), ""); c != 400 {
		t.Errorf("delete self = %d", c)
	}
	ad.do("PATCH", fmt.Sprintf("/admin/api/users/%d", bob), `{"status":"disabled"}`)
	if _, m := u.do("GET", "/api/me", ""); m["user"] != nil {
		t.Errorf("disabled user still signed in")
	}
	if c, _ := u.do("POST", "/api/auth/login", `{"email":"bob@example.com","password":"correct-horse-2"}`); c != 403 {
		t.Errorf("disabled login = %d", c)
	}
	ad.do("PATCH", fmt.Sprintf("/admin/api/users/%d", bob), `{"status":"active"}`)
	_, l := ad.do("POST", fmt.Sprintf("/admin/api/users/%d/reset", bob), "")
	_, token, _ := strings.Cut(l["link"].(string), "/login#reset=")
	if c, _ := u.do("POST", "/api/auth/recover", fmt.Sprintf(`{"token":%q,"password":"reset-by-admin-1"}`, token)); c != 200 {
		t.Fatalf("reset link = %d", c)
	}
	if c, _ := u.do("POST", "/api/auth/recover", fmt.Sprintf(`{"token":%q,"password":"reset-by-admin-2"}`, token)); c != 403 {
		t.Errorf("reset link reused = %d", c)
	}
	ad.do("PATCH", fmt.Sprintf("/admin/api/users/%d", bob), `{"role":"admin"}`)
	if c, _ := u.do("GET", "/admin/api/users", ""); c != 200 {
		t.Errorf("promoted user admin API = %d", c)
	}
	_, set := ad.do("GET", "/admin/api/settings", "")
	set["signups_closed"] = true
	ad.do("PUT", "/admin/api/settings", mustJSON(set))
	if c, _ := newAdmin(t, web.URL).do("POST", "/api/auth/signup", `{"email":"eve@example.com","password":"correct-horse-3"}`); c != 403 {
		t.Errorf("signup while closed = %d", c)
	}
}

func TestAdminHashMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := store.HashPassword("old-admin-pass-1")
	_ = st.SetKV(t.Context(), "admin_hash", h)
	cfg := config.Config{Brand: "X", Domains: []string{"mail.example.test"}, TTL: time.Hour, MaxSize: 1 << 20, PerInbox: 3}
	a, err := app.New(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	u, err := a.Store.FirstAdmin(t.Context())
	if err != nil || u.Email != "admin" || a.Store.KV(t.Context(), "admin_hash") != "" || a.Auth.SetupToken() != "" {
		t.Fatalf("migrated admin = %+v %v", u, err)
	}
	st.Close()
}

func TestMailboxOwnerMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE mailboxes (
  id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, email TEXT NOT NULL UNIQUE, label TEXT NOT NULL DEFAULT '',
  host TEXT NOT NULL, port INTEGER NOT NULL, username TEXT NOT NULL, secret TEXT NOT NULL DEFAULT '',
  auth TEXT NOT NULL DEFAULT 'password', client_id TEXT NOT NULL DEFAULT '', client_secret TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'pending', last_error TEXT NOT NULL DEFAULT '',
  last_sync INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
INSERT INTO mailboxes (kind, email, host, port, username, secret, created_at) VALUES ('gmail', 'old@gmail.com', 'imap.gmail.com', 993, 'old@gmail.com', 'pw', 1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Config{Brand: "X", Domains: []string{"mail.example.test"}, TTL: time.Hour, MaxSize: 1 << 20, PerInbox: 3, AdminPassword: "admin-pass-123"}
	a, err := app.New(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	adm, _ := a.Store.FirstAdmin(t.Context())
	mbs, _ := a.Store.MailboxesOf(t.Context(), adm.ID)
	if len(mbs) != 1 || mbs[0].Email != "old@gmail.com" || mbs[0].Secret != "pw" {
		t.Fatalf("admin's mailboxes after migration = %+v", mbs)
	}
}
