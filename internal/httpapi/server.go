// Package httpapi implements MZInbox's HTTP server, static web UI hosting,
// public temp-mail JSON API, user account endpoints, connected mailbox routes,
// Cloudflare Email Routing integration, and admin API.
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"strings"

	"mzinbox/internal/app"
	"mzinbox/web"
)

// Server serves all HTTP routes for an App instance.
type Server struct {
	a           *app.App
	version     string
	lookupHost  func(context.Context, string) ([]string, error)
	probePort25 func(context.Context) bool
}

// New creates a new HTTP Server for a.
func New(a *app.App, version string) *Server {
	if version == "" {
		version = "dev"
	}
	if a != nil && a.Backup != nil {
		a.Backup.SetVersion(version)
	}
	return &Server{a: a, version: version}
}

// Handler constructs the root http.Handler with all routes and security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		n, inboxes, err := s.a.Store.Stats(r.Context())
		if err != nil {
			writeErr(w, 500, "db")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "messages": n, "inboxes": inboxes})
	})
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("POST /api/address", s.newAddress)
	mux.HandleFunc("GET /api/suggest", s.suggest)
	mux.HandleFunc("GET /api/inbox/{address}", s.read(s.inbox))
	mux.HandleFunc("GET /api/inbox/{address}/wait", s.read(s.waitInbox))
	mux.HandleFunc("GET /api/inbox/{address}/qr.svg", s.read(s.qr))
	mux.HandleFunc("GET /api/inbox/{address}/{id}", s.read(s.message))
	mux.HandleFunc("GET /api/inbox/{address}/{id}/raw", s.read(s.raw))
	mux.HandleFunc("GET /api/inbox/{address}/{id}/file/{n}", s.read(s.file))
	mux.HandleFunc("DELETE /api/inbox/{address}/{id}", s.read(s.remove))
	s.userRoutes(mux)
	s.mailboxRoutes(mux)
	s.accountAPIRoutes(mux)
	s.notifyRoutes(mux)
	s.shareRoutes(mux)
	mux.HandleFunc("POST /api/ingest", s.ingest)
	mux.HandleFunc("PUT /api/inbox/{address}/{id}/pin", s.read(s.pin(true)))
	mux.HandleFunc("DELETE /api/inbox/{address}/{id}/pin", s.read(s.pin(false)))
	s.adminRoutes(mux)
	mux.Handle("GET /", staticHandler(web.FS))
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https: http:; style-src 'self' 'unsafe-inline'; frame-src 'self' about:; script-src 'self'; base-uri 'none'; form-action 'self'")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.a.Cfg.TrustProxy {
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			return v
		}
		if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" {
			return v
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			return strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (s *Server) publicURL(r *http.Request) string {
	if s.a.Cfg.PublicURL != "" {
		return strings.TrimRight(s.a.Cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || strings.Contains(r.Header.Get("CF-Visitor"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) publicBase(r *http.Request) string {
	if s.a.Cfg.PublicURL != "" {
		return strings.TrimSuffix(s.a.Cfg.PublicURL, "/")
	}
	return "https://" + r.Host
}

func secureReq(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" || r.Header.Get("CF-Visitor") != ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": map[string]string{"message": msg}})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeErr(w, 415, "JSON only")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, 400, "Invalid request")
		return false
	}
	return true
}

var errNoAt = errors.New("no @")

func mailParse(a string) (string, error) {
	l, d, ok := strings.Cut(a, "@")
	if !ok || l == "" || !strings.Contains(d, ".") || strings.ContainsAny(a, " <>,;") {
		return "", errNoAt
	}
	return a, nil
}

// staticHandler serves the embedded UI with content-hashed asset query strings.
func staticHandler(static fs.FS) http.Handler {
	h := sha256.New()
	assets := []string{"ui.js", "app.js", "app.css", "developers.js", "admin.js", "admin.css", "auth.js", "mailboxes.js", "mailboxes.css", "extras.js", "share.js"}
	for _, f := range assets {
		b, _ := fs.ReadFile(static, f)
		h.Write(b)
	}
	if entries, err := fs.ReadDir(static, "i18n"); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				b, _ := fs.ReadFile(static, "i18n/"+e.Name())
				h.Write(b)
			}
		}
	}
	ver := hex.EncodeToString(h.Sum(nil))[:12]
	stamp := func(name string) []byte {
		page, _ := fs.ReadFile(static, name)
		for _, a := range assets {
			page = bytes.ReplaceAll(page, []byte(`/`+a+`"`), []byte(`/`+a+`?v=`+ver+`"`))
		}
		return page
	}
	pages := map[string][]byte{
		"/": stamp("index.html"), "/index.html": stamp("index.html"),
		"/developers": stamp("developers.html"), "/admin": stamp("admin.html"),
		"/private": stamp("index.html"), "/login": stamp("login.html"), "/account": stamp("account.html"),
	}
	sharePage := stamp("share.html")
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/s/") && len(r.URL.Path) > 3 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
			_, _ = w.Write(sharePage)
			return
		}
		if page, ok := pages[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, no-transform")
			if r.URL.Path == "/admin" || r.URL.Path == "/private" || r.URL.Path == "/login" || r.URL.Path == "/account" {
				w.Header().Set("X-Robots-Tag", "noindex")
			}
			_, _ = w.Write(page)
			return
		}
		if r.URL.Path == "/admin.html" || r.URL.Path == "/developers.html" || r.URL.Path == "/login.html" || r.URL.Path == "/account.html" || r.URL.Path == "/share.html" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("v") != "" || strings.HasPrefix(r.URL.Path, "/fonts/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}
