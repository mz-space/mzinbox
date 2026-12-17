package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/store"
)

func (s *Server) setPrivate(ctx context.Context, u *store.User, addr string, private bool) (int, string) {
	if private {
		if o := s.a.Store.PrivateOwner(ctx, addr); o != 0 && o != u.ID {
			return 409, "That address is already private to someone else"
		}
		if !u.IsAdmin() && s.a.Store.PrivateOwner(ctx, addr) != u.ID && s.a.Store.PrivateCount(ctx, u.ID) >= s.a.S().PrivatePerUser {
			return 403, "You've reached the number of private addresses your account can have (" + strconv.Itoa(s.a.S().PrivatePerUser) + ")"
		}
	}
	s.a.Store.SetAddressPrivate(ctx, u.ID, addr, private)
	return 0, ""
}

func (s *Server) userLimits(u *store.User) map[string]any {
	set := s.a.S()
	return map[string]any{
		"new_per_hour": set.UserNewPerHour, "reads_per_min": set.UserReadsPerMin,
		"key_per_min": set.UserKeyPerMin, "keys": set.KeysPerUser, "private": set.PrivatePerUser,
		"mailboxes": set.MailboxesPerUser, "admin": u.IsAdmin(),
	}
}

func (s *Server) accountAPIRoutes(mux *http.ServeMux) {
	mine := func(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if u == nil {
				writeErr(w, 401, "Sign in first")
				return
			}
			h(w, r, u)
		}
	}
	mineOrKey := func(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if u == nil {
				if k := s.requestKey(r); k != nil && k.OwnerID != 0 {
					if !s.a.Limit.Allow("key:"+k.ID, k.PerMin, time.Minute) {
						writeErr(w, 429, "API key rate limit reached ("+strconv.Itoa(k.PerMin)+"/min)")
						return
					}
					u, _ = s.a.Store.UserByID(r.Context(), k.OwnerID)
				}
			}
			if u == nil {
				writeErr(w, 401, "Sign in or send a personal API key")
				return
			}
			h(w, r, u)
		}
	}

	keys := func(w http.ResponseWriter, r *http.Request, u *store.User, secret string) {
		ks, err := s.a.Store.KeysOf(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't read your keys")
			return
		}
		out := map[string]any{"keys": ks, "limits": s.userLimits(u)}
		if secret != "" {
			out["secret"] = secret
		}
		writeJSON(w, 200, out)
	}
	mux.HandleFunc("GET /api/me/keys", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) { keys(w, r, u, "") }))
	mux.HandleFunc("POST /api/me/keys", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct{ Name string }
		if !readJSON(w, r, &in) {
			return
		}
		ks, _ := s.a.Store.KeysOf(r.Context(), u.ID)
		if !u.IsAdmin() && len(ks) >= s.a.S().KeysPerUser {
			writeErr(w, 403, "You've reached the number of API keys your account can have ("+strconv.Itoa(s.a.S().KeysPerUser)+")")
			return
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = "API key"
		}
		_, secret, err := s.a.Store.CreateUserKey(r.Context(), u.ID, name, s.a.S().UserKeyPerMin)
		if err != nil {
			writeErr(w, 500, "Couldn't create the key")
			return
		}
		keys(w, r, u, secret)
	}))
	mux.HandleFunc("DELETE /api/me/keys/{id}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if !s.a.Store.DeleteKeyOf(r.Context(), r.PathValue("id"), u.ID) {
			writeErr(w, 404, "No such key")
			return
		}
		s.a.DropKeyCache()
		keys(w, r, u, "")
	}))

	addrs := func(w http.ResponseWriter, r *http.Request, u *store.User) {
		list, err := s.a.Store.UserAddresses(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't read your addresses")
			return
		}
		writeJSON(w, 200, map[string]any{"addresses": list, "limits": s.userLimits(u)})
	}
	mux.HandleFunc("GET /api/me/addresses", mineOrKey(addrs))
	mux.HandleFunc("PATCH /api/me/addresses/{address}", mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct{ Private *bool }
		if !readJSON(w, r, &in) || in.Private == nil {
			if in.Private == nil {
				writeErr(w, 400, "Say whether the address is private")
			}
			return
		}
		addr := strings.ToLower(r.PathValue("address"))
		if !s.a.Store.InHistory(r.Context(), u.ID, addr) {
			writeErr(w, 404, "That address isn't in your history")
			return
		}
		if code, msg := s.setPrivate(r.Context(), u, addr, *in.Private); code != 0 {
			writeErr(w, code, msg)
			return
		}
		addrs(w, r, u)
	}))
	mux.HandleFunc("DELETE /api/me/addresses/{address}", mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		s.a.Store.DeleteUserAddress(r.Context(), u.ID, r.PathValue("address"))
		addrs(w, r, u)
	}))
}
