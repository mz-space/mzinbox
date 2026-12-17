package httpapi

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"mzinbox/internal/store"
)

const (
	sessionCookie = "mzinbox_session"
	sessionTTL    = 14 * 24 * time.Hour
)

func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u *store.User) {
	exp := time.Now().Add(sessionTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: s.a.Auth.SignSession(u.ID, exp, u.PassHash), Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: secureReq(r), MaxAge: int(sessionTTL.Seconds()),
	})
	s.a.Store.TouchUserLogin(r.Context(), u.ID)
}

func clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func (s *Server) sessionUser(r *http.Request) *store.User {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 {
		return nil
	}
	uid, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || time.Now().Unix() > exp {
		return nil
	}
	u, err := s.a.Store.UserByID(r.Context(), uid)
	if err != nil || u.Status != "active" {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.a.Auth.SignSession(uid, exp, u.PassHash))) != 1 {
		return nil
	}
	return u
}

func (s *Server) isAdmin(r *http.Request) bool { return s.sessionUser(r).IsAdmin() }

func (s *Server) requesterID(r *http.Request) int64 {
	if u := s.sessionUser(r); u != nil {
		return u.ID
	}
	if k := s.requestKey(r); k != nil {
		return k.OwnerID
	}
	return 0
}

func (s *Server) userRoutes(mux *http.ServeMux) {
	ipSlow := func(w http.ResponseWriter, r *http.Request, bucket string, max int, per time.Duration) bool {
		if !s.a.Limit.Allow(bucket+":"+s.clientIP(r), max, per) {
			writeErr(w, 429, "Too many attempts, wait a few minutes")
			return false
		}
		return true
	}
	me := func(w http.ResponseWriter, u *store.User, extra map[string]any) {
		out := map[string]any{"user": u}
		for k, v := range extra {
			out[k] = v
		}
		writeJSON(w, 200, out)
	}

	mux.HandleFunc("POST /api/auth/signup", func(w http.ResponseWriter, r *http.Request) {
		if s.a.S().SignupsClosed {
			writeErr(w, 403, "Sign-ups are closed on this site")
			return
		}
		if !s.unlocked(r) && !s.isAdmin(r) {
			writeLocked(w)
			return
		}
		var in struct{ Email, Name, Password string }
		if !ipSlow(w, r, "signup", 5, time.Hour) || !readJSON(w, r, &in) {
			return
		}
		email := store.NormEmail(in.Email)
		if _, err := mailParse(email); err != nil {
			writeErr(w, 400, "Enter a valid email address")
			return
		}
		h, err := store.HashPassword(in.Password)
		if err != nil {
			writeErr(w, 400, "Password: "+err.Error())
			return
		}
		u, err := s.a.Store.CreateUser(r.Context(), email, in.Name, h, "user")
		if errors.Is(err, store.ErrEmailTaken) {
			writeErr(w, 409, "An account with that email already exists. Sign in instead.")
			return
		}
		if err != nil {
			writeErr(w, 500, "Couldn't create the account")
			return
		}
		codes, _ := s.a.Store.NewRecoveryCodes(r.Context(), u.ID)
		s.issueSession(w, r, u)
		slog.Info("signup", "user", u.Email)
		me(w, u, map[string]any{"recovery_codes": codes})
	})

	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email, Password string }
		if !ipSlow(w, r, "login", 10, 15*time.Minute) || !readJSON(w, r, &in) {
			return
		}
		email := store.NormEmail(in.Email)
		if !s.a.Limit.Allow("login-acct:"+email, 10, 15*time.Minute) {
			writeErr(w, 429, "Too many attempts for this account, wait a few minutes")
			return
		}
		u, err := s.a.Store.UserByEmail(r.Context(), email)
		if err != nil || bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(in.Password)) != nil {
			writeErr(w, 403, "Wrong email or password")
			return
		}
		if u.Status != "active" {
			writeErr(w, 403, "This account is disabled")
			return
		}
		s.issueSession(w, r, u)
		me(w, u, nil)
	})

	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, _ *http.Request) {
		clearSession(w)
		writeJSON(w, 200, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /api/auth/forgot", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email string }
		if !ipSlow(w, r, "forgot", 5, 15*time.Minute) || !readJSON(w, r, &in) {
			return
		}
		mo := s.a.Store.MailOut(r.Context())
		if !mo.Ready() {
			writeErr(w, 400, "Email reset isn't set up on this site. Use a recovery code, or ask the admin for a reset link.")
			return
		}
		email := store.NormEmail(in.Email)
		ok := map[string]any{"ok": true}
		if !s.a.Limit.Allow("forgot-acct:"+email, 3, time.Hour) {
			writeJSON(w, 200, ok)
			return
		}
		u, err := s.a.Store.UserByEmail(r.Context(), email)
		if err != nil || u.Status != "active" {
			writeJSON(w, 200, ok)
			return
		}
		tok, err := s.a.Store.NewResetToken(r.Context(), u.ID, time.Hour)
		if err != nil {
			writeErr(w, 500, "Couldn't create the link")
			return
		}
		brand := s.a.S().Brand
		link := s.publicBase(r) + "/login#reset=" + tok
		text := "Someone asked to reset the password for " + u.Email + " on " + brand + ".\n\n" +
			"Open this link to choose a new one (it works once, for 1 hour):\n" + link + "\n\n" +
			"If it wasn't you, ignore this email; your password stays the same.\n"
		if err := mo.Send(r.Context(), u.Email, "Reset your "+brand+" password", text); err != nil {
			slog.Warn("reset email", "user", u.Email, "err", err)
		}
		writeJSON(w, 200, ok)
	})

	mux.HandleFunc("POST /api/auth/recover", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Email, Code, Token, Password string }
		if !ipSlow(w, r, "recover", 10, 15*time.Minute) || !readJSON(w, r, &in) {
			return
		}
		h, err := store.HashPassword(in.Password)
		if err != nil {
			writeErr(w, 400, "Password: "+err.Error())
			return
		}
		var u *store.User
		if in.Token != "" {
			uid, ok := s.a.Store.UseResetToken(r.Context(), in.Token)
			if ok {
				u, _ = s.a.Store.UserByID(r.Context(), uid)
			}
			if u == nil {
				writeErr(w, 403, "This reset link is invalid or has expired")
				return
			}
		} else {
			u, err = s.a.Store.UserByEmail(r.Context(), in.Email)
			if err != nil || !s.a.Store.UseRecoveryCode(r.Context(), u.ID, in.Code) {
				writeErr(w, 403, "Wrong email or recovery code")
				return
			}
		}
		if err := s.a.Store.SetUserPassword(r.Context(), u.ID, h); err != nil {
			writeErr(w, 500, "Couldn't save the password")
			return
		}
		u.PassHash = h
		s.issueSession(w, r, u)
		me(w, u, map[string]any{"recovery_left": s.a.Store.RecoveryLeft(r.Context(), u.ID)})
	})

	signedIn := func(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if u == nil {
				writeErr(w, 401, "Sign in first")
				return
			}
			h(w, r, u)
		}
	}
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		u := s.sessionUser(r)
		if u == nil {
			writeJSON(w, 200, map[string]any{"user": nil, "signups_open": !s.a.S().SignupsClosed, "email_reset": s.a.Store.MailOut(r.Context()).Ready()})
			return
		}
		me(w, u, map[string]any{"recovery_left": s.a.Store.RecoveryLeft(r.Context(), u.ID), "signups_open": !s.a.S().SignupsClosed, "limits": s.userLimits(u)})
	})
	mux.HandleFunc("PUT /api/me/password", signedIn(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct{ Current, New string }
		if !readJSON(w, r, &in) {
			return
		}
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
	mux.HandleFunc("PATCH /api/me", signedIn(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Name           *string `json:"name"`
			PrivateDefault *string `json:"private_default"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Name != nil {
			s.a.Store.UpdateUserName(r.Context(), u.ID, *in.Name)
		}
		if in.PrivateDefault != nil {
			s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, *in.PrivateDefault)
		}
		u, _ = s.a.Store.UserByID(r.Context(), u.ID)
		me(w, u, nil)
	}))
	mux.HandleFunc("POST /api/me/recovery-codes", signedIn(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		codes, err := s.a.Store.NewRecoveryCodes(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't create codes")
			return
		}
		writeJSON(w, 200, map[string]any{"recovery_codes": codes})
	}))
}
