// Package store implements SQLite persistence for MZInbox using the pure-Go
// modernc.org/sqlite driver so the binary remains CGO-free.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps the SQLite database connection with support for atomic hot-swap
// during live backup restoration.
type Store struct {
	db     atomic.Pointer[sql.DB]
	path   string
	swapMu sync.RWMutex
}

func (s *Store) conn() *sql.DB { return s.db.Load() }

// Summary represents a single inbox message row.
type Summary struct {
	ID          string `json:"id"`
	From        string `json:"from"`
	Subject     string `json:"subject"`
	Snippet     string `json:"snippet"`
	ReceivedAt  int64  `json:"received_at"` // unix seconds
	Size        int    `json:"size"`
	HasHTML     bool   `json:"has_html"`
	Attachments int    `json:"attachments"`
	Code        string `json:"code"` // detected one-time code ("" when none)
	Link        string `json:"link"` // detected verification / sign-in link
	Pinned      bool   `json:"pinned"`
	To          string `json:"to,omitempty"` // recipient (useful when one view spans many addresses)
	ExpiresAt   int64  `json:"expires_at"`   // unix seconds when the message expires
	PinnedAt    int64  `json:"-"`
}

// Attachment describes one non-body MIME part.
type Attachment struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    int    `json:"size"`
	Blocked bool   `json:"blocked,omitempty"` // file type not allowed by admin
}

// Message is a full parsed email message.
type Message struct {
	Summary
	To                 string       `json:"to"`
	MailFrom           string       `json:"mail_from"`
	Date               string       `json:"date"`
	Text               string       `json:"text"`
	HTML               string       `json:"html"`
	Files              []Attachment `json:"files"`
	Raw                []byte       `json:"-"`
	AttachBytes        [][]byte     `json:"-"`
	MailboxID          int64        `json:"-"` // connected mailbox ID (0 = inbound SMTP/ingest)
	ReceivedAtOverride int64        `json:"-"` // explicit timestamp for IMAP backfill
}

// PrivateBox encodes a connected mailbox scope so it cannot collide with
// public email addresses.
func PrivateBox(mailbox int64, alias string) string {
	if alias == "" {
		return "@m" + strconv.FormatInt(mailbox, 10)
	}
	return "@m" + strconv.FormatInt(mailbox, 10) + ":" + alias
}

// boxWhere returns the SQL WHERE clause and arguments for a mailbox scope.
func boxWhere(box string) (string, []any) {
	if rest, ok := strings.CutPrefix(box, "@m"); ok {
		idStr, alias, _ := strings.Cut(rest, ":")
		id, _ := strconv.ParseInt(idStr, 10, 64)
		if alias == "" {
			return "mailbox_id = ?", []any{id}
		}
		return "mailbox_id = ? AND rcpt = ?", []any{id, alias}
	}
	return "mailbox_id = 0 AND rcpt = ?", []any{box}
}

// Open opens and migrates the SQLite database at path.
func Open(path string) (*Store, error) {
	db, err := openAndMigrate(path)
	if err != nil {
		return nil, err
	}
	st := &Store{path: path}
	st.db.Store(db)
	return st, nil
}

func openAndMigrate(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS messages (
  id TEXT PRIMARY KEY,
  rcpt TEXT NOT NULL,
  mail_from TEXT NOT NULL DEFAULT '',
  from_hdr TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  date_hdr TEXT NOT NULL DEFAULT '',
  snippet TEXT NOT NULL DEFAULT '',
  text_body TEXT NOT NULL DEFAULT '',
  html_body TEXT NOT NULL DEFAULT '',
  files TEXT NOT NULL DEFAULT '[]',
  size INTEGER NOT NULL DEFAULT 0,
  received_at INTEGER NOT NULL,
  raw BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_rcpt ON messages(rcpt, received_at DESC);
CREATE INDEX IF NOT EXISTS messages_age ON messages(received_at);`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS domains (
  name TEXT PRIMARY KEY, active INTEGER NOT NULL DEFAULT 1, public INTEGER NOT NULL DEFAULT 1,
  is_default INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS stats (day TEXT NOT NULL, kind TEXT NOT NULL, n INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (day, kind));
CREATE TABLE IF NOT EXISTS address_log (address TEXT NOT NULL, ip TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS address_log_addr ON address_log(address, created_at);`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	// Columns added after 0.1.x; duplicate-column errors on later starts are ignored.
	_, _ = db.Exec(`ALTER TABLE messages ADD COLUMN code TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE messages ADD COLUMN link TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE messages ADD COLUMN pinned_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE domains ADD COLUMN via TEXT NOT NULL DEFAULT 'mx'`)
	_, _ = db.Exec(`ALTER TABLE domains ADD COLUMN cf_token INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`ALTER TABLE messages ADD COLUMN mailbox_id INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS messages_mailbox ON messages(mailbox_id, received_at DESC)`)

	if err := migrateUsers(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateMailboxes(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateKeys(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateAccountAPI(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateNotify(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrateShares(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS cf_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT, label TEXT NOT NULL, token TEXT NOT NULL, created_at INTEGER NOT NULL)`); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Migrate legacy single Cloudflare token from settings into the token pool.
	var old string
	if db.QueryRow(`SELECT value FROM settings WHERE key = 'cf_token'`).Scan(&old) == nil && old != "" {
		if r, err := db.Exec(`INSERT INTO cf_tokens (label, token, created_at) VALUES ('Cloudflare', ?, ?)`, old, time.Now().Unix()); err == nil {
			id, _ := r.LastInsertId()
			_, _ = db.Exec(`UPDATE domains SET cf_token = ? WHERE via = 'cloudflare'`, id)
			_, _ = db.Exec(`DELETE FROM settings WHERE key = 'cf_token'`)
		}
	}
	return db, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	if db := s.conn(); db != nil {
		return db.Close()
	}
	return nil
}

// RandHex returns n cryptographically random bytes encoded as lowercase hex.
func RandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newID() string { return RandHex(12) }

// Save stores a parsed message for one recipient and trims that inbox to keep
// (unpinned messages are pruned first, oldest first).
func (s *Store) Save(ctx context.Context, rcpt string, m *Message, keep int) (string, error) {
	files, _ := json.Marshal(m.Files)
	id := newID()
	at := m.ReceivedAtOverride
	if at == 0 {
		at = time.Now().Unix()
	}
	_, err := s.conn().ExecContext(ctx, `INSERT INTO messages
 (id, rcpt, mail_from, from_hdr, subject, date_hdr, snippet, text_body, html_body, files, size, received_at, raw, code, link, mailbox_id)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, rcpt, m.MailFrom, m.From, m.Subject, m.Date, m.Snippet, m.Text, m.HTML, string(files), len(m.Raw), at, m.Raw, m.Code, m.Link, m.MailboxID)
	if err != nil {
		return "", err
	}
	_, err = s.conn().ExecContext(ctx, `DELETE FROM messages WHERE rcpt = ? AND mailbox_id = ? AND id NOT IN
 (SELECT id FROM messages WHERE rcpt = ? AND mailbox_id = ? ORDER BY pinned_at > 0 DESC, received_at DESC, rowid DESC LIMIT ?)`,
		rcpt, m.MailboxID, rcpt, m.MailboxID, keep)
	return id, err
}

// Inbox lists messages for a box, newest first.
func (s *Store) Inbox(ctx context.Context, box string) ([]Summary, error) {
	where, args := boxWhere(box)
	rows, err := s.conn().QueryContext(ctx, `SELECT id, from_hdr, subject, snippet, received_at, size, html_body <> '', files, code, link, pinned_at, rcpt
 FROM messages WHERE `+where+` ORDER BY received_at DESC, rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		var m Summary
		var files string
		if err := rows.Scan(&m.ID, &m.From, &m.Subject, &m.Snippet, &m.ReceivedAt, &m.Size, &m.HasHTML, &files, &m.Code, &m.Link, &m.PinnedAt, &m.To); err != nil {
			return nil, err
		}
		var f []Attachment
		_ = json.Unmarshal([]byte(files), &f)
		m.Attachments = len(f)
		m.Pinned = m.PinnedAt > 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// ErrNotFound is returned for an unknown (or inaccessible) record.
var ErrNotFound = errors.New("not found")

// Get loads one message belonging to box.
func (s *Store) Get(ctx context.Context, box, id string) (*Message, error) {
	m := &Message{}
	var files string
	where, args := boxWhere(box)
	err := s.conn().QueryRowContext(ctx, `SELECT id, rcpt, mail_from, from_hdr, subject, date_hdr, snippet, text_body, html_body, files, size, received_at, raw, code, link, pinned_at
 FROM messages WHERE id = ? AND `+where, append([]any{id}, args...)...).Scan(&m.ID, &m.To, &m.MailFrom, &m.From, &m.Subject, &m.Date, &m.Snippet,
		&m.Text, &m.HTML, &files, &m.Size, &m.ReceivedAt, &m.Raw, &m.Code, &m.Link, &m.PinnedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(files), &m.Files)
	m.Attachments = len(m.Files)
	m.HasHTML = m.HTML != ""
	m.Pinned = m.PinnedAt > 0
	return m, nil
}

// Delete removes one message belonging to box.
func (s *Store) Delete(ctx context.Context, box, id string) (bool, error) {
	where, args := boxWhere(box)
	r, err := s.conn().ExecContext(ctx, `DELETE FROM messages WHERE id = ? AND `+where, append([]any{id}, args...)...)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// Retention defines message expiration rules.
type Retention struct {
	TTL        time.Duration
	KeepLatest int
	KeepFor    time.Duration
	PinFor     time.Duration
}

// ExpiresAt calculates when a message expires given its 1-based rank (newest first).
func (r Retention) ExpiresAt(m *Summary, rank int) int64 {
	at := m.ReceivedAt + int64(r.TTL.Seconds())
	if rank <= r.KeepLatest {
		at = max(at, m.ReceivedAt+int64(r.KeepFor.Seconds()))
	}
	if m.PinnedAt > 0 {
		at = max(at, m.PinnedAt+int64(r.PinFor.Seconds()))
	}
	return at
}

// Expire deletes messages that have passed their retention window.
func (s *Store) Expire(ctx context.Context, rt Retention) (int64, error) {
	now := time.Now()
	r, err := s.conn().ExecContext(ctx, `DELETE FROM messages WHERE id IN (
 SELECT id FROM (SELECT id, received_at, pinned_at,
   ROW_NUMBER() OVER (PARTITION BY mailbox_id, rcpt ORDER BY received_at DESC, rowid DESC) AS rn FROM messages)
 WHERE received_at < ?
   AND NOT (rn <= ? AND received_at >= ?)
   AND NOT (pinned_at > 0 AND pinned_at >= ?))`,
		now.Add(-rt.TTL).Unix(), rt.KeepLatest, now.Add(-rt.KeepFor).Unix(), now.Add(-rt.PinFor).Unix())
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// ErrPinLimit indicates the inbox has reached its maximum pinned message count.
var ErrPinLimit = errors.New("pin limit")

// Pin pins or unpins a message in box, enforcing at most limit pins per inbox.
func (s *Store) Pin(ctx context.Context, box, id string, on bool, limit int) error {
	where, args := boxWhere(box)
	if !on {
		r, err := s.conn().ExecContext(ctx, `UPDATE messages SET pinned_at = 0 WHERE id = ? AND `+where, append([]any{id}, args...)...)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	}
	q := []any{time.Now().Unix(), id}
	q = append(q, args...)
	q = append(q, args...)
	r, err := s.conn().ExecContext(ctx, `UPDATE messages SET pinned_at = ? WHERE id = ? AND `+where+`
 AND (pinned_at > 0 OR (SELECT COUNT(*) FROM messages WHERE `+where+` AND pinned_at > 0) < ?)`,
		append(q, limit)...)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		if _, err := s.Get(ctx, box, id); err != nil {
			return err
		}
		return ErrPinLimit
	}
	return nil
}

// Rank returns a message's 1-based position in its inbox, newest first.
func (s *Store) Rank(ctx context.Context, box string, receivedAt int64) int {
	var n int
	where, args := boxWhere(box)
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE `+where+` AND received_at > ?`, append(args, receivedAt)...).Scan(&n)
	return n + 1
}

// Stats returns total stored messages and distinct recipient addresses.
func (s *Store) Stats(ctx context.Context) (messages, inboxes int, err error) {
	err = s.conn().QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT rcpt) FROM messages`).Scan(&messages, &inboxes)
	return
}

// BackdateMessage adjusts received_at for a message (used in tests).
func (s *Store) BackdateMessage(ctx context.Context, id string, receivedAt int64) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE messages SET received_at = ? WHERE id = ?`, receivedAt, id)
	return err
}

// BackdatePin adjusts pinned_at for a message (used in tests).
func (s *Store) BackdatePin(ctx context.Context, id string, pinnedAt int64) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE messages SET pinned_at = ? WHERE id = ?`, pinnedAt, id)
	return err
}
