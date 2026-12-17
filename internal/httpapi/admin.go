package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	netmail "net/mail"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"mzinbox/internal/app"
	"mzinbox/internal/mail"
	"mzinbox/internal/mailout"
	"mzinbox/internal/store"
)

const (
	siteCookie = "mzinbox_site"
	logoMax    = 256 << 10
)

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

func (s *Server) requestKey(r *http.Request) *store.APIKey {
	v := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if b, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		v = strings.TrimSpace(b)
	}
	if v == "" {
		return nil
	}
	k := s.a.LookupKey(r.Context(), v)
	if k != nil {
		go func(id string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s.a.Store.BumpKeyUsage(ctx, id)
		}(k.ID)
	}
	return k
}

func (s *Server) siteToken(exp int64) string {
	m := hmac.New(sha256.New, s.a.Auth.Secret())
	m.Write([]byte("site|" + strconv.FormatInt(exp, 10) + "|" + s.a.Store.KV(context.Background(), "lock_hash")))
	return strconv.FormatInt(exp, 10) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) unlocked(r *http.Request) bool {
	if !s.a.S().SiteLock || s.sessionUser(r) != nil {
		return true
	}
	c, err := r.Cookie(siteCookie)
	if err != nil {
		return false
	}
	exp, _, ok := strings.Cut(c.Value, ".")
	n, err := strconv.ParseInt(exp, 10, 64)
	if !ok || err != nil || time.Now().Unix() > n {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.siteToken(n))) == 1
}

func (s *Server) unlock(w http.ResponseWriter, r *http.Request) {
	if !s.a.Limit.Allow("unlock:"+s.clientIP(r), 10, 15*time.Minute) {
		writeErr(w, 429, "Too many attempts, wait a few minutes")
		return
	}
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	h := s.a.Store.KV(r.Context(), "lock_hash")
	if h == "" || bcrypt.CompareHashAndPassword([]byte(h), []byte(in.Password)) != nil {
		writeErr(w, 403, "Wrong password")
		return
	}
	exp := time.Now().Add(30 * 24 * time.Hour).Unix()
	http.SetCookie(w, &http.Cookie{
		Name: siteCookie, Value: s.siteToken(exp), Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secureReq(r), MaxAge: 30 * 24 * 3600,
	})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func writeLocked(w http.ResponseWriter) {
	writeJSON(w, 401, map[string]any{"error": map[string]string{"code": "locked", "message": "This site is private. Enter the password to continue."}})
}

type logoBlob struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

func (s *Server) logo(w http.ResponseWriter, r *http.Request) {
	var b logoBlob
	if json.Unmarshal([]byte(s.a.Store.KV(r.Context(), "logo")), &b) != nil || b.Data == "" {
		http.Redirect(w, r, "/favicon.svg", http.StatusFound)
		return
	}
	data, err := base64.StdEncoding.DecodeString(b.Data)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", b.Type)
	w.Header().Set("Cache-Control", "no-cache")
	if b.Type == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	_, _ = w.Write(data)
}

func (s *Server) adminRoutes(mux *http.ServeMux) {
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.isAdmin(r) {
				writeErr(w, 401, "Sign in first")
				return
			}
			h(w, r)
		}
	}
	slow := func(w http.ResponseWriter, r *http.Request) bool {
		if !s.a.Limit.Allow("admin-login:"+s.clientIP(r), 10, 15*time.Minute) {
			writeErr(w, 429, "Too many attempts, wait a few minutes")
			return false
		}
		return true
	}

	s.keyAndBrandRoutes(mux, guard)
	s.cloudflareRoutes(mux, guard)
	s.adminUserRoutes(mux, guard)
	s.mailOutRoutes(mux, guard)
	s.backupRoutes(mux, guard)

	mux.HandleFunc("GET /admin/api/session", func(w http.ResponseWriter, r *http.Request) {
		_, err := s.a.Store.FirstAdmin(r.Context())
		writeJSON(w, 200, map[string]bool{"setup_needed": errors.Is(err, store.ErrNotFound), "signed_in": s.isAdmin(r)})
	})
	mux.HandleFunc("POST /admin/api/setup", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token, Email, Password string }
		if !slow(w, r) || !readJSON(w, r, &in) {
			return
		}
		email := store.NormEmail(in.Email)
		if email == "" {
			email = "admin"
		}
		h, err := store.HashPassword(in.Password)
		if err != nil {
			writeErr(w, 400, "Password: "+err.Error())
			return
		}
		if !s.a.Auth.ConsumeSetupToken(in.Token) {
			writeErr(w, 403, "Wrong or used setup token (see the server log)")
			return
		}
		u, err := s.a.Store.CreateUser(r.Context(), email, "Admin", h, "admin")
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		s.issueSession(w, r, u)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/api/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email, Password string }
		if !slow(w, r) || !readJSON(w, r, &in) {
			return
		}
		var u *store.User
		var err error
		if strings.TrimSpace(in.Email) == "" {
			u, err = s.a.Store.FirstAdmin(r.Context())
		} else {
			u, err = s.a.Store.UserByEmail(r.Context(), in.Email)
		}
		if err != nil || bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(in.Password)) != nil {
			writeErr(w, 403, "Wrong email or password")
			return
		}
		if !u.IsAdmin() {
			writeErr(w, 403, "This account isn't an admin")
			return
		}
		s.issueSession(w, r, u)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/api/logout", func(w http.ResponseWriter, _ *http.Request) {
		clearSession(w)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /admin/api/password", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Current, New string }
		if !readJSON(w, r, &in) {
			return
		}
		u := s.sessionUser(r)
		if bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(in.Current)) != nil {
			writeErr(w, 403, "The current password is wrong")
			return
		}
		h, err := store.HashPassword(in.New)
		if err != nil {
			writeErr(w, 400, "Password: "+err.Error())
			return
		}
		if err := s.a.Store.SetUserPassword(r.Context(), u.ID, h); err != nil {
			writeErr(w, 500, "Couldn't save the password")
			return
		}
		u.PassHash = h
		s.issueSession(w, r, u)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))

	mux.HandleFunc("GET /admin/api/overview", guard(s.adminOverview))
	mux.HandleFunc("POST /admin/api/check-name", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Name string }
		if !readJSON(w, r, &in) {
			return
		}
		name, _ := mail.SplitAddress(in.Name)
		rules := s.a.S().NameRules()
		v := mail.JudgeName(name, rules)
		samples := make([]string, 6)
		for i := range samples {
			samples[i] = mail.RandomName(rules)
		}
		writeJSON(w, 200, map[string]any{"name": name, "verdict": v, "samples": samples})
	}))
	mux.HandleFunc("GET /admin/api/settings", guard(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, s.a.S()) }))
	mux.HandleFunc("PUT /admin/api/settings", guard(func(w http.ResponseWriter, r *http.Request) {
		in := *s.a.S()
		if !readJSON(w, r, &in) {
			return
		}
		out, err := s.a.UpdateSettings(r.Context(), in)
		if err != nil {
			writeErr(w, 500, "Couldn't save")
			return
		}
		writeJSON(w, 200, out)
	}))
	mux.HandleFunc("GET /admin/api/domains", guard(func(w http.ResponseWriter, r *http.Request) {
		var proxied, port25 bool
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); proxied = s.hostnameProxied(r.Context()) }()
		go func() { defer wg.Done(); port25 = s.smtpPort25(r.Context()) }()
		wg.Wait()
		writeJSON(w, 200, map[string]any{
			"domains":          s.a.Domains(),
			"hostname":         s.a.Cfg.Hostname,
			"ips":              s.publicIPs(),
			"hostname_proxied": proxied,
			"smtp_addr":        s.a.Cfg.SMTPAddr,
			"smtp_port25":      port25,
		})
	}))
	mux.HandleFunc("POST /admin/api/domains", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name   string
			Public *bool
			Via    string
			cfPick
		}
		if !readJSON(w, r, &in) {
			return
		}
		name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Name)), ".")
		if !domainRe.MatchString(name) {
			writeErr(w, 400, "That isn't a valid domain name")
			return
		}
		pub := in.Public == nil || *in.Public
		if err := s.a.AddDomain(r.Context(), name, pub); err != nil {
			s.domainErr(w, err)
			return
		}
		if in.Via == "cloudflare" {
			if err := s.switchVia(r, name, "cloudflare", in.cfPick); err != nil {
				_ = s.a.DeleteDomain(r.Context(), name)
				writeErr(w, 502, err.Error())
				return
			}
		}
		writeJSON(w, 200, map[string]any{"domains": s.a.Domains()})
	}))
	mux.HandleFunc("PATCH /admin/api/domains/{name}", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Active, Public, Default *bool }
		if !readJSON(w, r, &in) {
			return
		}
		if err := s.a.UpdateDomain(r.Context(), r.PathValue("name"), in.Active, in.Public, in.Default); err != nil {
			s.domainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"domains": s.a.Domains()})
	}))
	mux.HandleFunc("DELETE /admin/api/domains/{name}", guard(func(w http.ResponseWriter, r *http.Request) {
		if err := s.a.DeleteDomain(r.Context(), r.PathValue("name")); err != nil {
			s.domainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"domains": s.a.Domains()})
	}))
	mux.HandleFunc("GET /admin/api/domains/{name}/check", guard(s.checkDomain))
	mux.HandleFunc("GET /admin/api/messages", guard(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		rows, total, err := s.a.Store.Search(r.Context(), strings.TrimSpace(r.URL.Query().Get("q")), limit)
		if err != nil {
			writeErr(w, 500, "Search failed")
			return
		}
		writeJSON(w, 200, map[string]any{"messages": rows, "total": total})
	}))
	mux.HandleFunc("DELETE /admin/api/messages/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		if ok, err := s.a.Store.DeleteAny(r.Context(), r.PathValue("id")); err != nil || !ok {
			writeErr(w, 404, "Message not found")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("GET /admin/api/export", guard(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="mzinbox-settings.json"`)
		writeJSON(w, 200, map[string]any{"version": 1, "settings": s.a.S(), "domains": s.a.Domains()})
	}))
	mux.HandleFunc("POST /admin/api/import", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Settings *app.Settings  `json:"settings"`
			Domains  []store.Domain `json:"domains"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Settings != nil {
			if _, err := s.a.UpdateSettings(r.Context(), *in.Settings); err != nil {
				writeErr(w, 500, "Couldn't save settings")
				return
			}
		}
		for _, d := range in.Domains {
			name := strings.ToLower(strings.TrimSpace(d.Name))
			if domainRe.MatchString(name) {
				_ = s.a.AddDomain(r.Context(), name, d.Public)
			}
		}
		writeJSON(w, 200, map[string]any{"settings": s.a.S(), "domains": s.a.Domains()})
	}))
}

func (s *Server) keyAndBrandRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /api/unlock", s.unlock)
	mux.HandleFunc("GET /brand/logo", s.logo)

	mux.HandleFunc("GET /admin/api/keys", guard(func(w http.ResponseWriter, r *http.Request) {
		keys, err := s.a.Store.Keys(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't list keys")
			return
		}
		writeJSON(w, 200, map[string]any{"keys": keys})
	}))
	mux.HandleFunc("POST /admin/api/keys", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name   string `json:"name"`
			PerMin int    `json:"per_min"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" || len(in.Name) > 60 {
			writeErr(w, 400, "Give the key a name (up to 60 characters)")
			return
		}
		if in.PerMin <= 0 {
			in.PerMin = 300
		}
		in.PerMin = min(in.PerMin, 100000)
		k, secret, err := s.a.Store.CreateKey(r.Context(), in.Name, in.PerMin)
		if err != nil {
			writeErr(w, 500, "Couldn't create the key")
			return
		}
		writeJSON(w, 200, map[string]any{"key": k, "secret": secret})
	}))
	mux.HandleFunc("DELETE /admin/api/keys/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		if !s.a.Store.DeleteKey(r.Context(), r.PathValue("id")) {
			writeErr(w, 404, "No such key")
			return
		}
		s.a.DropKeyCache()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("PUT /admin/api/lock", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Enabled  bool   `json:"enabled"`
			Password string `json:"password"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Password != "" {
			if len(in.Password) < 6 || len(in.Password) > 128 {
				writeErr(w, 400, "Use 6–128 characters")
				return
			}
			h, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
			if err != nil || s.a.Store.SetKV(r.Context(), "lock_hash", string(h)) != nil {
				writeErr(w, 500, "Couldn't save the password")
				return
			}
		}
		if in.Enabled && s.a.Store.KV(r.Context(), "lock_hash") == "" {
			writeErr(w, 400, "Set a site password first")
			return
		}
		set := *s.a.S()
		set.SiteLock = in.Enabled
		out, err := s.a.UpdateSettings(r.Context(), set)
		if err != nil {
			writeErr(w, 500, "Couldn't save")
			return
		}
		writeJSON(w, 200, map[string]any{"site_lock": out.SiteLock, "has_password": s.a.Store.KV(r.Context(), "lock_hash") != ""})
	}))
	mux.HandleFunc("GET /admin/api/lock", guard(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"site_lock": s.a.S().SiteLock, "has_password": s.a.Store.KV(r.Context(), "lock_hash") != ""})
	}))
	mux.HandleFunc("PUT /admin/api/logo", guard(func(w http.ResponseWriter, r *http.Request) {
		var in logoBlob
		if !readJSON(w, r, &in) {
			return
		}
		switch in.Type {
		case "image/png", "image/jpeg", "image/webp", "image/svg+xml":
		default:
			writeErr(w, 400, "Use a PNG, JPEG, WebP or SVG image")
			return
		}
		data, err := base64.StdEncoding.DecodeString(in.Data)
		if err != nil || len(data) == 0 || len(data) > logoMax {
			writeErr(w, 400, "The image must be at most 256 KB")
			return
		}
		b, _ := json.Marshal(in)
		if err := s.a.Store.SetKV(r.Context(), "logo", string(b)); err != nil {
			writeErr(w, 500, "Couldn't save the logo")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("DELETE /admin/api/logo", guard(func(w http.ResponseWriter, r *http.Request) {
		_ = s.a.Store.SetKV(r.Context(), "logo", "")
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
}

func (s *Server) adminUserRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	list := func(w http.ResponseWriter, r *http.Request) {
		us, err := s.a.Store.Users(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't read users")
			return
		}
		me := s.sessionUser(r)
		counts := s.a.Store.MailboxCountsByOwner(r.Context())
		writeJSON(w, 200, map[string]any{
			"users": us, "me": me.ID, "signups_open": !s.a.S().SignupsClosed,
			"mailboxes": counts, "mailboxes_per_user": s.a.S().MailboxesPerUser,
		})
	}
	mux.HandleFunc("GET /admin/api/users", guard(list))
	mux.HandleFunc("PATCH /admin/api/users/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in struct{ Role, Status, Name *string }
		if !readJSON(w, r, &in) {
			return
		}
		u, err := s.a.Store.UserByID(r.Context(), id)
		if err != nil {
			writeErr(w, 404, "No such user")
			return
		}
		self := s.sessionUser(r).ID == id
		losingAdmin := u.IsAdmin() && ((in.Role != nil && *in.Role != "admin") || (in.Status != nil && *in.Status != "active"))
		if losingAdmin && (self || s.a.Store.AdminCount(r.Context()) <= 1) {
			writeErr(w, 400, "Keep at least one active admin, and don't lock yourself out")
			return
		}
		if in.Role != nil && (*in.Role == "admin" || *in.Role == "user") {
			s.a.Store.UpdateUserRole(r.Context(), id, *in.Role)
		}
		if in.Status != nil && (*in.Status == "active" || *in.Status == "disabled") {
			s.a.Store.UpdateUserStatus(r.Context(), id, *in.Status)
		}
		if in.Name != nil {
			s.a.Store.UpdateUserName(r.Context(), id, *in.Name)
		}
		list(w, r)
	}))
	mux.HandleFunc("DELETE /admin/api/users/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		u, err := s.a.Store.UserByID(r.Context(), id)
		if err != nil {
			writeErr(w, 404, "No such user")
			return
		}
		if s.sessionUser(r).ID == id || (u.IsAdmin() && s.a.Store.AdminCount(r.Context()) <= 1) {
			writeErr(w, 400, "You can't delete yourself or the last admin")
			return
		}
		if mbs, err := s.a.Store.MailboxesOf(r.Context(), id); err == nil {
			for _, m := range mbs {
				_ = s.a.Store.DeleteMailbox(r.Context(), m.ID)
				s.a.Sync.Restart(m.ID)
			}
		}
		s.a.Store.DeleteUser(r.Context(), id)
		list(w, r)
	}))
	mux.HandleFunc("POST /admin/api/users/{id}/reset", guard(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if _, err := s.a.Store.UserByID(r.Context(), id); err != nil {
			writeErr(w, 404, "No such user")
			return
		}
		tok, err := s.a.Store.NewResetToken(r.Context(), id, 48*time.Hour)
		if err != nil {
			writeErr(w, 500, "Couldn't create the link")
			return
		}
		writeJSON(w, 200, map[string]string{"link": s.publicBase(r) + "/login#reset=" + tok})
	}))
}

func (s *Server) mailOutRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /admin/api/mail-out", guard(func(w http.ResponseWriter, r *http.Request) {
		m := s.a.Store.MailOut(r.Context())
		writeJSON(w, 200, map[string]any{"mail_out": m.View(), "ready": m.Ready()})
	}))
	mux.HandleFunc("PUT /admin/api/mail-out", guard(func(w http.ResponseWriter, r *http.Request) {
		var in mailout.Config
		if !readJSON(w, r, &in) {
			return
		}
		old := s.a.Store.MailOut(r.Context())
		in.Provider = strings.TrimSpace(in.Provider)
		switch in.Provider {
		case "", "smtp", "resend", "cloudflare":
		default:
			writeErr(w, 400, "Pick SMTP, Resend or Cloudflare")
			return
		}
		in.From = strings.TrimSpace(in.From)
		if in.Provider != "" {
			if _, err := netmail.ParseAddress(in.From); err != nil {
				writeErr(w, 400, "Enter the sender, e.g. MZInbox <noreply@example.com>")
				return
			}
		}
		if in.SMTPPass == "" {
			in.SMTPPass = old.SMTPPass
		}
		if in.ResendKey == "" {
			in.ResendKey = old.ResendKey
		}
		if in.CFToken == "" {
			in.CFToken = old.CFToken
		}
		in.SMTPHost, in.SMTPUser, in.CFAccount = strings.TrimSpace(in.SMTPHost), strings.TrimSpace(in.SMTPUser), strings.TrimSpace(in.CFAccount)
		if err := s.a.Store.SetMailOut(r.Context(), in); err != nil {
			writeErr(w, 500, "Couldn't save")
			return
		}
		writeJSON(w, 200, map[string]any{"mail_out": in.View(), "ready": in.Ready()})
	}))
	mux.HandleFunc("POST /admin/api/mail-out/test", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ To string }
		if !readJSON(w, r, &in) {
			return
		}
		to := strings.TrimSpace(in.To)
		if _, err := mailParse(to); err != nil {
			to = s.sessionUser(r).Email
		}
		if _, err := mailParse(to); err != nil {
			writeErr(w, 400, "Enter an address to send the test to")
			return
		}
		brand := s.a.S().Brand
		if err := s.a.Store.MailOut(r.Context()).Send(r.Context(), to, "Test email from "+brand,
			"This is a test from "+brand+". Password-reset emails will be sent the same way."); err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "to": to})
	}))
}

func (s *Server) domainErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, 404, "No such domain")
	case errors.Is(err, app.ErrExists), errors.Is(err, app.ErrLastDomain):
		writeErr(w, 409, err.Error())
	default:
		writeErr(w, 500, "Couldn't update the domain")
	}
}

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 30
	}
	series, err := s.a.Store.Series(r.Context(), days)
	if err != nil {
		writeErr(w, 500, "Couldn't read stats")
		return
	}
	msgs, inboxes, _ := s.a.Store.Stats(r.Context())
	var tot store.DayStat
	for _, d := range series {
		tot.Created += d.Created
		tot.Received += d.Received
		tot.Rejected += d.Rejected
	}
	writeJSON(w, 200, map[string]any{
		"series": series, "totals": tot, "stored_messages": msgs, "active_inboxes": inboxes,
		"db_bytes": s.a.Store.DBSize(r.Context()), "domains": len(s.a.Domains()), "version": s.version,
	})
}

func (s *Server) checkDomain(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	for _, d := range s.a.Domains() {
		if d.Name == name && d.Via == "cloudflare" {
			ok, note := s.checkCloudflare(ctx, name)
			out := map[string]any{"mx": []any{}, "ok": ok, "via": "cloudflare", "note": note}
			if !ok {
				out["error"] = note
			}
			writeJSON(w, 200, out)
			return
		}
	}
	res := net.DefaultResolver
	want := map[string]bool{}
	for _, ip := range s.publicIPs() {
		want[ip] = true
	}
	if ips, err := s.resolveHost(ctx, s.a.Cfg.Hostname); err == nil {
		for _, ip := range ips {
			if !isCloudflareIPStr(ip) {
				want[ip] = true
			}
		}
	}
	type mxRow struct {
		Host  string   `json:"host"`
		Pref  uint16   `json:"pref"`
		IPs   []string `json:"ips"`
		Match bool     `json:"match"`
	}
	out := struct {
		MX       []mxRow `json:"mx"`
		Hostname string  `json:"hostname"`
		OK       bool    `json:"ok"`
		Error    string  `json:"error,omitempty"`
	}{MX: []mxRow{}, Hostname: s.a.Cfg.Hostname}
	mxs, err := res.LookupMX(ctx, name)
	if err != nil {
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			out.Error = "No MX record. Add one pointing at " + s.a.Cfg.Hostname + "."
		} else {
			out.Error = "DNS lookup failed: " + err.Error()
		}
		writeJSON(w, 200, out)
		return
	}
	for _, mx := range mxs {
		host := strings.TrimSuffix(mx.Host, ".")
		row := mxRow{Host: host, Pref: mx.Pref, IPs: []string{}}
		row.Match = strings.EqualFold(host, s.a.Cfg.Hostname)
		if ips, err := res.LookupHost(ctx, host); err == nil {
			row.IPs = ips
			for _, ip := range ips {
				if want[ip] {
					row.Match = true
				}
			}
		}
		out.OK = out.OK || row.Match
		out.MX = append(out.MX, row)
	}
	if !out.OK {
		out.Error = "MX doesn't point at " + s.a.Cfg.Hostname + " yet."
	}
	writeJSON(w, 200, out)
}
