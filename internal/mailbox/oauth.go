package mailbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"mzinbox/internal/config"
	"mzinbox/internal/store"
)

// Provider token endpoints (exported as variables for tests).
var (
	MSLoginURL     = "https://login.microsoftonline.com"
	GoogleTokenURL = "https://oauth2.googleapis.com/token"
)

const (
	gmailScope = "https://mail.google.com/"
	msScope    = "offline_access openid email https://outlook.office.com/IMAP.AccessAsUser.All"
)

type oauthPending struct {
	verifier, redirect string
	owner              int64
	at                 time.Time
}

// OAuth handles Microsoft and Google OAuth2 flows for connected mailboxes.
type OAuth struct {
	cfg   config.Config
	store *store.Store
	mu    sync.Mutex
	state map[string]oauthPending
}

// NewOAuth constructs an OAuth helper.
func NewOAuth(cfg config.Config, st *store.Store) *OAuth {
	return &OAuth{cfg: cfg, store: st, state: map[string]oauthPending{}}
}

func (o *OAuth) msTenant() string {
	if o.cfg.MSTenant != "" {
		return o.cfg.MSTenant
	}
	return "common"
}

func randURL(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// MSAuthURL starts a Microsoft PKCE sign-in and keeps its state for 10 minutes.
func (o *OAuth) MSAuthURL(redirect string, owner int64) string {
	state, verifier := randURL(24), randURL(48)
	o.mu.Lock()
	for k, v := range o.state {
		if time.Since(v.at) > 10*time.Minute {
			delete(o.state, k)
		}
	}
	o.state[state] = oauthPending{verifier: verifier, redirect: redirect, owner: owner, at: time.Now()}
	o.mu.Unlock()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id": {o.cfg.MSClientID}, "response_type": {"code"}, "redirect_uri": {redirect},
		"response_mode": {"query"}, "scope": {msScope}, "state": {state}, "prompt": {"select_account"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	return MSLoginURL + "/" + o.msTenant() + "/oauth2/v2.0/authorize?" + q.Encode()
}

type msTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	IDToken string `json:"id_token"`
	Error   string `json:"error"`
	Desc    string `json:"error_description"`
}

func (o *OAuth) msToken(ctx context.Context, form url.Values) (msTokens, error) {
	form.Set("client_id", o.cfg.MSClientID)
	if o.cfg.MSClientSecret != "" {
		form.Set("client_secret", o.cfg.MSClientSecret)
	}
	form.Set("scope", msScope)
	return postToken(ctx, MSLoginURL+"/"+o.msTenant()+"/oauth2/v2.0/token", form)
}

// MSFinish exchanges the authorization code for tokens and the account email.
func (o *OAuth) MSFinish(ctx context.Context, state, code string) (email, refresh string, owner int64, err error) {
	o.mu.Lock()
	p, ok := o.state[state]
	delete(o.state, state)
	o.mu.Unlock()
	if !ok || time.Since(p.at) > 10*time.Minute {
		return "", "", 0, errors.New("this sign-in expired, start it again from your account")
	}
	t, err := o.msToken(ctx, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {p.redirect}, "code_verifier": {p.verifier},
	})
	if err != nil {
		return "", "", 0, err
	}
	if t.Refresh == "" {
		return "", "", 0, errors.New("Microsoft sent no refresh token (offline_access missing?)")
	}
	email = idTokenEmail(t.IDToken)
	if email == "" {
		return "", "", 0, errors.New("couldn't read the account's address from Microsoft's answer")
	}
	return email, t.Refresh, p.owner, nil
}

func idTokenEmail(tok string) string {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return ""
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email     string `json:"email"`
		Preferred string `json:"preferred_username"`
	}
	if json.Unmarshal(body, &claims) != nil {
		return ""
	}
	for _, v := range []string{claims.Email, claims.Preferred} {
		if strings.Contains(v, "@") {
			return strings.ToLower(v)
		}
	}
	return ""
}

// AccessToken returns a fresh IMAP access token for an OAuth mailbox, persisting
// any rotated refresh token.
func (o *OAuth) AccessToken(ctx context.Context, m store.Mailbox) (string, error) {
	tok, refresh, err := o.Refresh(ctx, m)
	if err != nil {
		return "", err
	}
	if refresh != "" && refresh != m.Secret {
		o.store.UpdateMailboxSecret(ctx, m.ID, refresh)
	}
	return tok, nil
}

// Refresh trades a mailbox's refresh token for an access token.
func (o *OAuth) Refresh(ctx context.Context, m store.Mailbox) (access, refresh string, err error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m.Secret}}
	var endpoint, hint string
	switch m.Kind {
	case "outlook":
		cid, csec := m.ClientID, m.ClientSecret
		if cid == "" {
			cid, csec = o.cfg.MSClientID, o.cfg.MSClientSecret
		}
		if cid == "" {
			return "", "", errors.New("no Microsoft client id for this mailbox")
		}
		form.Set("client_id", cid)
		if csec != "" {
			form.Set("client_secret", csec)
		}
		form.Set("scope", msScope)
		endpoint = MSLoginURL + "/" + o.msTenant() + "/oauth2/v2.0/token"
		hint = "re-import this Outlook account"
	case "gmail":
		if m.ClientID == "" {
			return "", "", errors.New("no Google client id for this mailbox")
		}
		form.Set("client_id", m.ClientID)
		form.Set("client_secret", m.ClientSecret)
		form.Set("scope", gmailScope)
		endpoint = GoogleTokenURL
		hint = "re-import this Gmail account"
	default:
		return "", "", errors.New("mailbox is not an OAuth account")
	}
	t, err := postToken(ctx, endpoint, form)
	if err != nil {
		return "", "", fmt.Errorf("%w (%s)", err, hint)
	}
	return t.Access, t.Refresh, nil
}

func postToken(ctx context.Context, endpoint string, form url.Values) (msTokens, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return msTokens{}, fmt.Errorf("can't reach the provider: %w", err)
	}
	defer res.Body.Close()
	var t msTokens
	_ = json.NewDecoder(res.Body).Decode(&t)
	if t.Error != "" || t.Access == "" {
		msg := FirstLine(t.Desc)
		if msg == "" {
			msg = t.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return t, errors.New("token refused: " + strings.TrimSpace(msg))
	}
	return t, nil
}

// FirstLine returns the first non-empty line of s (trimmed to 200 chars).
func FirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
