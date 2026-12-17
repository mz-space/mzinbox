// Package app holds the shared runtime state behind SMTP, HTTP, and /admin:
// atomically swapped settings and domains, message delivery, rate limiting,
// API key caching, and session authentication state.
package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mzinbox/internal/backup"
	"mzinbox/internal/config"
	"mzinbox/internal/mail"
	"mzinbox/internal/mailbox"
	"mzinbox/internal/notify"
	"mzinbox/internal/ratelimit"
	"mzinbox/internal/store"
)

const settingsVersion = 2

var accentRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// Settings contains all runtime configuration modifiable by an administrator.
type Settings struct {
	Brand            string   `json:"brand"`
	TTLMinutes       int      `json:"ttl_minutes"`
	PerInbox         int      `json:"per_inbox"`
	KeepLatest       int      `json:"keep_latest"`
	KeepDays         int      `json:"keep_days"`
	PinMax           int      `json:"pin_max"`
	PinDays          int      `json:"pin_days"`
	MaxSizeMB        int      `json:"max_size_mb"`
	NewPerHour       int      `json:"new_per_hour"`
	ReadsPerMin      int      `json:"reads_per_min"`
	SMTPPerMin       int      `json:"smtp_per_min"`
	NameMin          int      `json:"name_min"`
	NameMax          int      `json:"name_max"`
	RandomStyle      string   `json:"random_style"` // "human" | "word" | "chars"
	RandomLen        int      `json:"random_len"`
	BuiltinOff       bool     `json:"builtin_off"`
	Version          int      `json:"version"`
	Forbidden        []string `json:"forbidden"`
	ReuseDays        int      `json:"reuse_days"`
	BlockSenders     []string `json:"block_senders"`
	AllowSenders     []string `json:"allow_senders"`
	AttachTypes      []string `json:"attach_types"`
	FooterText       string   `json:"footer_text"`
	SiteLock         bool     `json:"site_lock"`
	SignupsClosed    bool     `json:"signups_closed"`
	MailboxesPerUser int      `json:"mailboxes_per_user"`
	UserNewPerHour   int      `json:"user_new_per_hour"`
	UserReadsPerMin  int      `json:"user_reads_per_min"`
	UserKeyPerMin    int      `json:"user_key_per_min"`
	KeysPerUser      int      `json:"keys_per_user"`
	PrivatePerUser   int      `json:"private_per_user"`
	Accent           string   `json:"accent"`
}

// DefaultSettings builds default runtime settings seeded from environment config.
func DefaultSettings(c config.Config) Settings {
	return Settings{
		Brand: c.Brand, TTLMinutes: int(c.TTL.Minutes()), PerInbox: c.PerInbox, MaxSizeMB: int(c.MaxSize >> 20),
		NewPerHour: c.NewPerHour, ReadsPerMin: c.ReadsPerMin, SMTPPerMin: c.SMTPPerMin,
		KeepLatest: 0, KeepDays: 7, PinMax: 3, PinDays: 7,
		NameMin: 3, NameMax: 32, RandomStyle: "human", RandomLen: 10, Version: settingsVersion,
		Forbidden: []string{"admin", "administrator", "postmaster", "hostmaster", "webmaster", "abuse", "root", "security",
			"support", "info", "noreply", "no-reply", "mailer-daemon", "billing", "sales"},
		BlockSenders: []string{}, AllowSenders: []string{}, AttachTypes: []string{},
	}
}

// Normalize clamps every setting into a safe range.
func (s *Settings) Normalize() {
	clamp := func(v, lo, hi, def int) int {
		if v == 0 {
			v = def
		}
		return min(max(v, lo), hi)
	}
	s.Brand = strings.TrimSpace(s.Brand)
	if s.Brand == "" || s.Brand == "MZTemp" {
		s.Brand = "MZInbox"
	}
	s.TTLMinutes = clamp(s.TTLMinutes, 5, 60*24*30, 1440)
	s.PerInbox = clamp(s.PerInbox, 1, 500, 50)
	s.KeepLatest = min(max(s.KeepLatest, 0), s.PerInbox)
	s.KeepDays = clamp(s.KeepDays, 1, 365, 7)
	s.PinMax = min(max(s.PinMax, 0), s.PerInbox)
	s.PinDays = clamp(s.PinDays, 1, 365, 7)
	s.MailboxesPerUser = clamp(s.MailboxesPerUser, 1, 1000, 5)
	s.UserNewPerHour = clamp(s.UserNewPerHour, 1, 100000, 200)
	s.UserReadsPerMin = clamp(s.UserReadsPerMin, 10, 100000, 600)
	s.UserKeyPerMin = clamp(s.UserKeyPerMin, 10, 100000, 300)
	s.KeysPerUser = clamp(s.KeysPerUser, 1, 100, 5)
	s.PrivatePerUser = clamp(s.PrivatePerUser, 1, 10000, 25)
	s.MaxSizeMB = clamp(s.MaxSizeMB, 1, 50, 10)
	s.NewPerHour = clamp(s.NewPerHour, 1, 10000, 30)
	s.ReadsPerMin = clamp(s.ReadsPerMin, 10, 10000, 120)
	s.SMTPPerMin = clamp(s.SMTPPerMin, 1, 10000, 60)
	s.NameMin = clamp(s.NameMin, 1, 32, 3)
	s.NameMax = clamp(s.NameMax, s.NameMin, 64, 32)
	switch s.RandomStyle {
	case "human", "word", "chars":
	default:
		s.RandomStyle = "human"
	}
	s.RandomLen = clamp(s.RandomLen, 6, 24, 10)
	s.ReuseDays = min(max(s.ReuseDays, 0), 365)
	s.Forbidden = cleanList(s.Forbidden, false)
	s.BlockSenders = cleanList(s.BlockSenders, true)
	s.AllowSenders = cleanList(s.AllowSenders, true)
	exts := cleanList(s.AttachTypes, false)
	for i, e := range exts {
		exts[i] = strings.TrimPrefix(e, ".")
	}
	s.AttachTypes = exts
	if s.Accent = strings.ToLower(strings.TrimSpace(s.Accent)); !accentRe.MatchString(s.Accent) {
		s.Accent = ""
	}
	s.FooterText = strings.TrimSpace(s.FooterText)
	if len(s.FooterText) > 300 {
		s.FooterText = s.FooterText[:300]
	}
}

// NameRules converts settings into mail.NameRules.
func (s *Settings) NameRules() mail.NameRules {
	return mail.NameRules{
		NameMin:     s.NameMin,
		NameMax:     s.NameMax,
		RandomStyle: s.RandomStyle,
		RandomLen:   s.RandomLen,
		BuiltinOff:  s.BuiltinOff,
		Forbidden:   s.Forbidden,
	}
}

// Retention converts settings into store.Retention.
func (s *Settings) Retention() store.Retention {
	return store.Retention{
		TTL:        time.Duration(s.TTLMinutes) * time.Minute,
		KeepLatest: s.KeepLatest,
		KeepFor:    time.Duration(s.KeepDays) * 24 * time.Hour,
		PinFor:     time.Duration(s.PinDays) * 24 * time.Hour,
	}
}

func cleanList(in []string, keepAt bool) []string {
	out, seen := []string{}, map[string]bool{}
	for _, v := range in {
		v = strings.ToLower(strings.TrimSpace(v))
		if !keepAt {
			v = strings.TrimPrefix(v, "@")
		}
		if v == "" || len(v) > 254 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) >= 2000 {
			break
		}
	}
	return out
}

// App ties together configuration, persistence, rate limiting, and background sync.
type App struct {
	Cfg        config.Config
	Store      *store.Store
	Limit      *ratelimit.Limiter
	Auth       *AdminAuth
	OAuth      *mailbox.OAuth
	Sync       *mailbox.Syncer
	Backup     *backup.Manager
	Notify     *notify.Dispatcher
	Wait       *WaitBroker
	settings   atomic.Pointer[Settings]
	domains    atomic.Pointer[[]store.Domain]
	keys       keyCache
	smtpProbes smtpProbeSet
}

type smtpProbeSet struct {
	active atomic.Int32
	mu     sync.Mutex
	seen   map[string]bool
}

// BeginSMTPProbe registers a one-time EHLO hostname token to detect whether
// an inbound port-25 probe reaches this MZInbox SMTP server.
func (a *App) BeginSMTPProbe(token string) {
	a.smtpProbes.mu.Lock()
	if a.smtpProbes.seen == nil {
		a.smtpProbes.seen = map[string]bool{}
	}
	a.smtpProbes.seen[token] = false
	a.smtpProbes.active.Add(1)
	a.smtpProbes.mu.Unlock()
}

// MarkSMTPProbe records that an inbound SMTP session presented helo.
func (a *App) MarkSMTPProbe(helo string) {
	if a.smtpProbes.active.Load() == 0 {
		return
	}
	a.smtpProbes.mu.Lock()
	if _, ok := a.smtpProbes.seen[helo]; ok {
		a.smtpProbes.seen[helo] = true
	}
	a.smtpProbes.mu.Unlock()
}

// EndSMTPProbe unregisters token and reports whether it was seen by SMTP.
func (a *App) EndSMTPProbe(token string) bool {
	a.smtpProbes.mu.Lock()
	seen := a.smtpProbes.seen[token]
	delete(a.smtpProbes.seen, token)
	a.smtpProbes.active.Add(-1)
	a.smtpProbes.mu.Unlock()
	return seen
}

// New loads or seeds settings, domains, and admin authentication state.
func New(ctx context.Context, cfg config.Config, st *store.Store) (*App, error) {
	a := &App{
		Cfg:    cfg,
		Store:  st,
		Limit:  ratelimit.New(),
		OAuth:  mailbox.NewOAuth(cfg, st),
		Notify: notify.NewDispatcher(ctx, st),
		Wait:   newWaitBroker(),
	}
	a.Sync = mailbox.NewSyncer(st, a.OAuth, func() (int, int, int) {
		s := a.S()
		return s.TTLMinutes, s.MaxSizeMB, s.PerInbox
	})
	a.Sync.SetOnDeliver(func(m store.Mailbox, rcpt, msgID string, msg *store.Message) {
		a.Wait.Publish(fmt.Sprintf("owner:%d", m.OwnerID))
		at := msg.ReceivedAtOverride
		if at == 0 {
			at = time.Now().Unix()
		}
		a.Notify.Dispatch(notify.Event{
			OwnerID: m.OwnerID, MailboxID: m.ID, MailboxEmail: m.Email, MailboxLabel: m.Label,
			Group: m.Group, Tags: m.Tags, Address: rcpt, MessageID: msgID,
			From: msg.From, Subject: msg.Subject, Snippet: msg.Snippet,
			Code: msg.Code, Link: msg.Link, ReceivedAt: at, Brand: a.S().Brand,
		})
	})
	a.Sync.SetMZPanelPoll(cfg.MZPanelPollInterval)
	a.Backup = backup.NewManager(st, cfg.Hostname, backup.Hooks{
		BeforeSwap: a.Sync.StopAll,
		AfterSwap:  a.ReloadAfterRestore,
	})

	s := DefaultSettings(cfg)
	raw := st.KV(ctx, "settings")
	if raw == "" {
		if err := a.saveSettings(ctx, s); err != nil {
			return nil, err
		}
	} else {
		s.Version = 0
		_ = json.Unmarshal([]byte(raw), &s)
		if s.Version < 2 {
			s.RandomStyle, s.Version = "human", settingsVersion
			_ = a.saveSettings(ctx, s)
		}
	}
	s.Normalize()
	a.settings.Store(&s)

	n, err := st.DomainCount(ctx)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		for i, d := range cfg.Domains {
			if _, err := st.InsertDomain(ctx, d, true, i == 0); err != nil {
				return nil, err
			}
		}
	}
	if err := a.ReloadDomains(ctx); err != nil {
		return nil, err
	}
	a.Auth, err = a.initAdmin(ctx)
	if err != nil {
		return a, err
	}
	err = st.AssignLegacyMailboxes(ctx)
	return a, err
}

// ReloadAfterRestore refreshes in-memory runtime state (settings, domains,
// session signing secret, API key cache, and mailbox syncers) after an atomic
// database restore.
func (a *App) ReloadAfterRestore(ctx context.Context) error {
	s := DefaultSettings(a.Cfg)
	if raw := a.Store.KV(ctx, "settings"); raw != "" {
		s.Version = 0
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return err
		}
	}
	s.Normalize()
	a.settings.Store(&s)

	if err := a.ReloadDomains(ctx); err != nil {
		return err
	}
	if a.Auth != nil {
		sec := a.Store.KV(ctx, "session_secret")
		if sec == "" {
			sec = store.RandHex(32)
			if err := a.Store.SetKV(ctx, "session_secret", sec); err != nil {
				return err
			}
		}
		if b, err := hex.DecodeString(sec); err == nil && len(b) > 0 {
			a.Auth.SetSecret(b)
		}
	}
	a.DropKeyCache()
	if a.Sync != nil {
		a.Sync.Reload()
	}
	return nil
}

// S returns the current runtime settings (do not mutate the returned pointer).
func (a *App) S() *Settings { return a.settings.Load() }

func (a *App) saveSettings(ctx context.Context, s Settings) error {
	b, _ := json.Marshal(s)
	return a.Store.SetKV(ctx, "settings", string(b))
}

// UpdateSettings validates, persists, and atomically swaps in new settings.
func (a *App) UpdateSettings(ctx context.Context, s Settings) (Settings, error) {
	s.Normalize()
	if err := a.saveSettings(ctx, s); err != nil {
		return s, err
	}
	a.settings.Store(&s)
	return s, nil
}

// SenderAllowed checks a sender address against the block and allow lists.
func (a *App) SenderAllowed(addr string) bool {
	s := a.S()
	addr = strings.ToLower(strings.TrimSpace(addr))
	dom := addr
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		dom = addr[i+1:]
	}
	match := func(list []string) bool {
		for _, e := range list {
			switch {
			case strings.HasPrefix(e, "@") && (dom == e[1:] || strings.HasSuffix(dom, "."+e[1:])):
				return true
			case strings.Contains(e, "@") && e == addr:
				return true
			case !strings.Contains(e, "@") && (dom == e || strings.HasSuffix(dom, "."+e)):
				return true
			}
		}
		return false
	}
	if match(s.BlockSenders) {
		return false
	}
	return len(s.AllowSenders) == 0 || match(s.AllowSenders)
}

// AttachmentAllowed checks a filename against the allowed attachment extensions.
func (a *App) AttachmentAllowed(name string) bool {
	exts := a.S().AttachTypes
	if len(exts) == 0 {
		return true
	}
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	ext := strings.ToLower(name[i+1:])
	for _, e := range exts {
		if e == ext {
			return true
		}
	}
	return false
}

// Delivery errors shared by SMTP and Cloudflare HTTPS ingest.
var (
	ErrTooBig    = errors.New("message too big")
	ErrSender    = errors.New("sender not accepted here")
	ErrRecipient = errors.New("no such recipient here")
)

// RecipientOK reports whether addr is a deliverable address of an active domain.
func (a *App) RecipientOK(addr string) bool {
	at := strings.LastIndexByte(addr, '@')
	return at > 0 && a.Accepts(addr[at+1:]) && mail.ValidLocal(addr[:at])
}

// Deliver parses and stores raw for each accepted recipient after size and sender checks.
func (a *App) Deliver(ctx context.Context, from string, rcpts []string, raw []byte, src string) error {
	set := a.S()
	if len(raw) > set.MaxSizeMB<<20 {
		return ErrTooBig
	}
	from = strings.ToLower(strings.TrimSpace(from))
	m := mail.ParseMessage(raw)
	m.MailFrom = from
	if (from != "" && !a.SenderAllowed(from)) || (mail.HeaderAddress(m.From) != "" && !a.SenderAllowed(mail.HeaderAddress(m.From))) {
		a.Store.Bump(ctx, store.StatRejected, 1)
		return ErrSender
	}
	now := time.Now().Unix()
	for _, rc := range rcpts {
		msgID, err := a.Store.Save(ctx, rc, m, set.PerInbox)
		if err != nil {
			slog.Error("store", "err", err)
			return err
		}
		a.Wait.Publish("addr:" + strings.ToLower(rc))
		if ownerID := a.Store.PrivateOwner(ctx, rc); ownerID != 0 {
			a.Notify.Dispatch(notify.Event{
				OwnerID: ownerID, MailboxID: 0, Address: rc, MessageID: msgID,
				From: m.From, Subject: m.Subject, Snippet: m.Snippet,
				Code: m.Code, Link: m.Link, ReceivedAt: now, Brand: set.Brand,
			})
		}
	}
	a.Store.Bump(ctx, store.StatReceived, len(rcpts))
	slog.Info("received", "from", from, "rcpts", len(rcpts), "size", len(raw), "via", src)
	return nil
}

// IngestKey returns (creating on first use) the shared secret for Cloudflare Email Worker ingest.
func (a *App) IngestKey(ctx context.Context) string {
	k := a.Store.KV(ctx, "ingest_key")
	if k == "" {
		k = store.RandHex(24)
		_ = a.Store.SetKV(ctx, "ingest_key", k)
	}
	return k
}
