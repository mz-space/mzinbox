package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"

	"mzinbox/internal/store"
)

// AdminAuth manages session signing and first-time admin setup state.
type AdminAuth struct {
	mu         sync.Mutex
	secret     []byte
	setupToken string
}

// Secret returns the HMAC secret used to sign session and site-lock cookies.
func (au *AdminAuth) Secret() []byte {
	au.mu.Lock()
	defer au.mu.Unlock()
	return au.secret
}

// SetSecret replaces the HMAC signing secret (used after a live database restore).
func (au *AdminAuth) SetSecret(sec []byte) {
	au.mu.Lock()
	au.secret = sec
	au.mu.Unlock()
}

// SetupToken returns the one-time setup token when no admin exists yet.
func (au *AdminAuth) SetupToken() string {
	au.mu.Lock()
	defer au.mu.Unlock()
	return au.setupToken
}

// ConsumeSetupToken verifies tok in constant time and clears it if valid.
func (au *AdminAuth) ConsumeSetupToken(tok string) bool {
	au.mu.Lock()
	defer au.mu.Unlock()
	if au.setupToken == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(au.setupToken)) != 1 {
		return false
	}
	au.setupToken = ""
	return true
}

// SignSession creates a signed session cookie value bound to uid, expiry, and passHash.
func (au *AdminAuth) SignSession(uid, exp int64, passHash string) string {
	m := hmac.New(sha256.New, au.Secret())
	m.Write([]byte(strconv.FormatInt(uid, 10) + "|" + strconv.FormatInt(exp, 10) + "|" + passHash))
	return strconv.FormatInt(uid, 10) + "." + strconv.FormatInt(exp, 10) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *App) initAdmin(ctx context.Context) (*AdminAuth, error) {
	au := &AdminAuth{}
	sec := a.Store.KV(ctx, "session_secret")
	if sec == "" {
		sec = store.RandHex(32)
		if err := a.Store.SetKV(ctx, "session_secret", sec); err != nil {
			return nil, err
		}
	}
	au.secret, _ = hex.DecodeString(sec)
	ok, err := a.ensureAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		au.setupToken = store.RandHex(8)
		slog.Warn("admin not set up: open /admin and use this one-time setup token", "token", au.setupToken)
	}
	return au, nil
}

func (a *App) ensureAdmin(ctx context.Context) (bool, error) {
	if old := a.Store.KV(ctx, "admin_hash"); old != "" {
		if _, err := a.Store.FirstAdmin(ctx); errors.Is(err, store.ErrNotFound) {
			if _, err := a.Store.CreateUser(ctx, "admin", "Admin", old, "admin"); err != nil && !errors.Is(err, store.ErrEmailTaken) {
				return false, err
			}
			slog.Info("admin password moved to the user account \"admin\"")
		}
		a.Store.DeleteKV(ctx, "admin_hash")
	}
	adm, err := a.Store.FirstAdmin(ctx)
	if pw := a.Cfg.AdminPassword; pw != "" {
		h, herr := store.HashPassword(pw)
		if herr != nil {
			return false, herr
		}
		switch {
		case errors.Is(err, store.ErrNotFound):
			if _, err := a.Store.CreateUser(ctx, "admin", "Admin", h, "admin"); err != nil {
				return false, err
			}
			return true, nil
		case err == nil && bcrypt.CompareHashAndPassword([]byte(adm.PassHash), []byte(pw)) != nil:
			if err := a.Store.SetUserPassword(ctx, adm.ID, h); err != nil {
				return false, err
			}
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// keyCache caches hashed API keys to avoid a SQLite query on every request.
type keyCache struct {
	mu sync.Mutex
	m  map[string]*store.APIKey
}

// LookupKey resolves a plaintext API key secret using the in-memory cache.
func (a *App) LookupKey(ctx context.Context, secret string) *store.APIKey {
	if !strings.HasPrefix(secret, "mzt_") || len(secret) > 80 {
		return nil
	}
	h := store.KeyHash(secret)
	a.keys.mu.Lock()
	defer a.keys.mu.Unlock()
	if a.keys.m == nil {
		a.keys.m = map[string]*store.APIKey{}
	}
	if k, ok := a.keys.m[h]; ok {
		return k
	}
	k, err := a.Store.LookupKeyByHash(ctx, h)
	if err != nil {
		return nil
	}
	a.keys.m[h] = k
	return k
}

// DropKeyCache clears the in-memory API key cache after revocations.
func (a *App) DropKeyCache() {
	a.keys.mu.Lock()
	a.keys.m = nil
	a.keys.mu.Unlock()
}
