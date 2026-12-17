package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	netmail "net/mail"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"

	"mzinbox/internal/mail"
	"mzinbox/internal/store"
)

// IsGmail reports whether dom is gmail.com or googlemail.com.
func IsGmail(dom string) bool { return dom == "gmail.com" || dom == "googlemail.com" }

// Canonical returns the canonical mailbox address (drops +tags everywhere and
// dots on gmail.com).
func Canonical(addr string) string {
	addr = strings.ToLower(strings.TrimSpace(addr))
	local, dom, ok := strings.Cut(addr, "@")
	if !ok {
		return addr
	}
	local, _, _ = strings.Cut(local, "+")
	if IsGmail(dom) {
		local, dom = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	return local + "@" + dom
}

// RecipientOf determines which alias of account a raw message was addressed to.
func RecipientOf(raw []byte, account string) string {
	want := Canonical(account)
	msg, err := netmail.ReadMessage(strings.NewReader(string(headerOnly(raw))))
	if err == nil {
		var base string
		for _, h := range []string{"To", "Cc", "X-Original-To", "Delivered-To"} {
			list, _ := msg.Header.AddressList(h)
			for _, a := range list {
				addr := strings.ToLower(a.Address)
				if Canonical(addr) != want {
					continue
				}
				if addr != strings.ToLower(account) {
					return addr
				}
				base = addr
			}
		}
		if base != "" {
			return base
		}
	}
	return strings.ToLower(account)
}

func headerOnly(raw []byte) []byte {
	s := string(raw)
	if i := strings.Index(s, "\r\n\r\n"); i >= 0 {
		return []byte(s[:i+4])
	}
	if i := strings.Index(s, "\n\n"); i >= 0 {
		return []byte(s[:i+2])
	}
	return raw
}

// IMAPDial connects and authenticates an IMAP client (swappable in tests).
var IMAPDial = func(m store.Mailbox, secret string, opts *imapclient.Options) (*imapclient.Client, error) {
	addr := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	if opts.Dialer == nil {
		opts.Dialer = &net.Dialer{Timeout: 20 * time.Second}
	}
	c, err := imapclient.DialTLS(addr, opts)
	if err != nil {
		return nil, fmt.Errorf("can't reach %s: %w", addr, err)
	}
	if m.Auth == "oauth" {
		err = c.Authenticate(&xoauth2{user: m.Username, token: secret})
	} else {
		err = c.Login(m.Username, secret).Wait()
	}
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("sign-in refused: %w", err)
	}
	return c, nil
}

type xoauth2 struct{ user, token string }

func (x *xoauth2) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + x.user + "\x01auth=Bearer " + x.token + "\x01\x01"), nil
}

func (x *xoauth2) Next([]byte) ([]byte, error) { return []byte{}, nil }

var _ sasl.Client = (*xoauth2)(nil)

// Limits supplies dynamic runtime limits needed by the IMAP syncer.
type Limits func() (ttlMinutes, maxSizeMB, perInbox int)

// Syncer runs one background sync session per active connected mailbox
// (read-only IMAP IDLE for Gmail/Outlook/IMAP, REST polling for MZPanel).
type Syncer struct {
	store       *store.Store
	oauth       *OAuth
	limits      Limits
	mu          sync.Mutex
	running     map[int64]*syncRun
	ctx         context.Context
	mzpanelPoll time.Duration
	onDeliver   func(m store.Mailbox, rcpt, msgID string, msg *store.Message)
}

// SetOnDeliver registers an optional callback invoked after a synced message is persisted.
func (sy *Syncer) SetOnDeliver(fn func(m store.Mailbox, rcpt, msgID string, msg *store.Message)) {
	sy.mu.Lock()
	sy.onDeliver = fn
	sy.mu.Unlock()
}

type syncRun struct {
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
}

// NewSyncer creates a Syncer backed by st and oauth.
func NewSyncer(st *store.Store, oauth *OAuth, limits Limits) *Syncer {
	return &Syncer{store: st, oauth: oauth, limits: limits, running: map[int64]*syncRun{}, mzpanelPoll: DefaultMZPanelPoll}
}

// SetMZPanelPoll configures the polling interval for MZPanel mailboxes.
func (sy *Syncer) SetMZPanelPoll(d time.Duration) {
	if d <= 0 {
		return
	}
	sy.mu.Lock()
	sy.mzpanelPoll = d
	sy.mu.Unlock()
}

func (sy *Syncer) mzpanelPollInterval() time.Duration {
	sy.mu.Lock()
	d := sy.mzpanelPoll
	sy.mu.Unlock()
	if d <= 0 {
		return DefaultMZPanelPoll
	}
	return d
}

// Start launches sync loops for all active mailboxes.
func (sy *Syncer) Start(ctx context.Context) {
	sy.mu.Lock()
	sy.ctx = ctx
	sy.mu.Unlock()
	list, err := sy.store.Mailboxes(ctx)
	if err != nil {
		slog.Error("mailboxes", "err", err)
		return
	}
	for _, m := range list {
		if m.Active {
			sy.Restart(m.ID)
		}
	}
}

// Restart restarts a mailbox's session, or stops it if deleted or inactive.
func (sy *Syncer) Restart(id int64) {
	sy.mu.Lock()
	defer sy.mu.Unlock()
	prev := sy.running[id]
	if prev != nil {
		prev.cancel()
		delete(sy.running, id)
	}
	if sy.ctx == nil {
		return
	}
	m, err := sy.store.Mailbox(sy.ctx, id)
	if err != nil || !m.Active {
		return
	}
	ctx, cancel := context.WithCancel(sy.ctx)
	r := &syncRun{cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	sy.running[id] = r
	kind := m.Kind
	go func() {
		defer close(r.done)
		if prev != nil {
			<-prev.done
		}
		if ctx.Err() != nil {
			return
		}
		if kind == "mzpanel" {
			sy.mzpanelLoop(ctx, id, r.wake)
		} else {
			sy.loop(ctx, id, r.wake)
		}
	}()
}

// StopAll cancels all active mailbox sync sessions (used before swapping the database).
func (sy *Syncer) StopAll() {
	sy.mu.Lock()
	defer sy.mu.Unlock()
	for id, r := range sy.running {
		r.cancel()
		delete(sy.running, id)
	}
}

// Reload stops all running mailbox sync sessions and starts sessions for every
// active mailbox currently in the store (used after a database restore).
func (sy *Syncer) Reload() {
	sy.StopAll()
	sy.mu.Lock()
	ctx := sy.ctx
	sy.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	sy.Start(ctx)
}

// Wake nudges a running session to check for new messages immediately.
func (sy *Syncer) Wake(id int64) {
	sy.mu.Lock()
	defer sy.mu.Unlock()
	if r := sy.running[id]; r != nil {
		select {
		case r.wake <- struct{}{}:
		default:
		}
	}
}

func (sy *Syncer) loop(ctx context.Context, id int64, wake chan struct{}) {
	backoff := 15 * time.Second
	for ctx.Err() == nil {
		m, err := sy.store.Mailbox(ctx, id)
		if err != nil || !m.Active {
			return
		}
		start := time.Now()
		err = sy.session(ctx, m, wake)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("mailbox sync", "mailbox", m.Email, "err", err)
			sy.store.SetMailboxState(context.WithoutCancel(ctx), id, "error", err.Error())
		}
		if time.Since(start) > 5*time.Minute {
			backoff = 15 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Minute)
	}
}

func (sy *Syncer) session(ctx context.Context, m store.Mailbox, wake chan struct{}) error {
	secret := m.Secret
	if m.Auth == "oauth" {
		tok, err := sy.oauth.AccessToken(ctx, m)
		if err != nil {
			return err
		}
		secret = tok
	}
	exists := make(chan struct{}, 1)
	opts := &imapclient.Options{UnilateralDataHandler: &imapclient.UnilateralDataHandler{
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				select {
				case exists <- struct{}{}:
				default:
				}
			}
		},
	}}
	c, err := IMAPDial(m, secret, opts)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	folders := []string{"INBOX"}
	if junk := junkFolder(c); junk != "" {
		folders = append(folders, junk)
	}
	for ctx.Err() == nil {
		for _, f := range folders {
			if err := sy.syncFolder(ctx, c, m, f); err != nil {
				return fmt.Errorf("%s: %w", f, err)
			}
		}
		sy.store.SetMailboxState(ctx, m.ID, "ok", "")
		if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return err
		}
		idle, err := c.Idle()
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-exists:
		case <-wake:
		case <-time.After(5 * time.Minute):
		case <-c.Closed():
		}
		_ = idle.Close()
		if err := idle.Wait(); err != nil && ctx.Err() == nil {
			return err
		}
	}
	return nil
}

func junkFolder(c *imapclient.Client) string {
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		return ""
	}
	for _, d := range list {
		for _, a := range d.Attrs {
			if a == imap.MailboxAttrJunk {
				return d.Mailbox
			}
		}
	}
	for _, d := range list {
		if n := strings.ToLower(d.Mailbox); n == "junk" || n == "spam" || n == "junk email" {
			return d.Mailbox
		}
	}
	return ""
}

const backfillMax = 30

func (sy *Syncer) syncFolder(ctx context.Context, c *imapclient.Client, m store.Mailbox, folder string) error {
	sel, err := c.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return err
	}
	validity, last, err := sy.store.MailboxFolderState(ctx, m.ID, folder)
	fresh := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	save := func(uid uint32) {
		sy.store.SaveMailboxFolderState(context.WithoutCancel(ctx), m.ID, folder, sel.UIDValidity, uid)
	}
	if sel.NumMessages == 0 {
		if fresh || validity != sel.UIDValidity {
			save(uint32(sel.UIDNext) - 1)
		}
		return nil
	}
	ttlMinutes, _, _ := sy.limits()
	var uids []imap.UID
	switch {
	case fresh:
		since := time.Now().Add(-time.Duration(ttlMinutes) * time.Minute)
		res, err := c.UIDSearch(&imap.SearchCriteria{Since: since}, nil).Wait()
		if err != nil {
			return err
		}
		uids = res.AllUIDs()
		if len(uids) > backfillMax {
			uids = uids[len(uids)-backfillMax:]
		}
	case validity != sel.UIDValidity:
		save(uint32(sel.UIDNext) - 1)
		return nil
	default:
		if uint32(sel.UIDNext) <= last+1 {
			return nil
		}
		var set imap.UIDSet
		set.AddRange(imap.UID(last+1), 0)
		res, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
		if err != nil {
			return err
		}
		for _, u := range res.AllUIDs() {
			if uint32(u) > last {
				uids = append(uids, u)
			}
		}
	}
	high := last
	if fresh {
		high = 0
	}
	for i := 0; i < len(uids); i += 10 {
		batch := uids[i:min(i+10, len(uids))]
		if err := sy.fetch(ctx, c, m, batch); err != nil {
			return err
		}
		for _, u := range batch {
			high = max(high, uint32(u))
		}
		save(high)
	}
	if fresh {
		save(max(high, uint32(sel.UIDNext)-1))
	}
	return nil
}

func (sy *Syncer) fetch(ctx context.Context, c *imapclient.Client, m store.Mailbox, uids []imap.UID) error {
	set := imap.UIDSetNum(uids...)
	opts := &imap.FetchOptions{
		UID: true, InternalDate: true, RFC822Size: true,
		BodySection: []*imap.FetchItemBodySection{{Peek: true}},
	}
	msgs, err := c.Fetch(set, opts).Collect()
	if err != nil {
		return err
	}
	_, maxSizeMB, _ := sy.limits()
	limit := int64(maxSizeMB) << 20
	for _, msg := range msgs {
		if msg.RFC822Size > limit {
			continue
		}
		var raw []byte
		for _, b := range msg.BodySection {
			raw = b.Bytes
		}
		if len(raw) == 0 {
			continue
		}
		if err := sy.Deliver(ctx, m, raw, msg.InternalDate); err != nil {
			slog.Warn("mailbox store", "mailbox", m.Email, "err", err)
		}
	}
	return nil
}

// Deliver parses and stores one fetched message under its resolved alias.
func (sy *Syncer) Deliver(ctx context.Context, m store.Mailbox, raw []byte, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	msg := mail.ParseMessage(raw)
	msg.MailFrom = mail.HeaderAddress(msg.From)
	msg.MailboxID = m.ID
	if !at.IsZero() && at.Before(time.Now()) {
		msg.ReceivedAtOverride = at.Unix()
	}
	rcpt := RecipientOf(raw, m.Email)
	_, _, perInbox := sy.limits()
	// Commit with an uncancellable context so a concurrent Restart cannot leave
	// a message inserted while aborting before the folder UID cursor is saved.
	wctx := context.WithoutCancel(ctx)
	msgID, err := sy.store.Save(wctx, rcpt, msg, perInbox)
	if err != nil {
		return err
	}
	sy.store.Bump(wctx, store.StatReceived, 1)
	sy.mu.Lock()
	cb := sy.onDeliver
	sy.mu.Unlock()
	if cb != nil {
		cb(m, rcpt, msgID, msg)
	}
	via := "imap " + m.Email
	if m.Kind == "mzpanel" {
		via = "mzpanel " + m.Email
	}
	slog.Info("received", "from", msg.MailFrom, "rcpts", 1, "size", len(raw), "via", via)
	return nil
}

// Test verifies a mailbox can authenticate and select INBOX read-only, updating
// m.Secret if the OAuth provider rotates the refresh token.
func (sy *Syncer) Test(ctx context.Context, m *store.Mailbox) error {
	secret := m.Secret
	if m.Auth == "oauth" {
		tok, refresh, err := sy.oauth.Refresh(ctx, *m)
		if err != nil {
			return err
		}
		if refresh != "" {
			m.Secret = refresh
		}
		secret = tok
	}
	c, err := IMAPDial(*m, secret, &imapclient.Options{})
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	return err
}
