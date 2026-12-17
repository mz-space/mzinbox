package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func migrateMailboxes(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS mailboxes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  kind TEXT NOT NULL,
  owner_id INTEGER NOT NULL DEFAULT 0,
  email TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  host TEXT NOT NULL,
  port INTEGER NOT NULL,
  username TEXT NOT NULL,
  secret TEXT NOT NULL DEFAULT '',
  auth TEXT NOT NULL DEFAULT 'password',
  client_id TEXT NOT NULL DEFAULT '',
  client_secret TEXT NOT NULL DEFAULT '',
  active INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'pending',
  last_error TEXT NOT NULL DEFAULT '',
  last_sync INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  UNIQUE (owner_id, email));
CREATE TABLE IF NOT EXISTS mailbox_folders (
  mailbox_id INTEGER NOT NULL, folder TEXT NOT NULL,
  uid_validity INTEGER NOT NULL DEFAULT 0, last_uid INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (mailbox_id, folder));`)
	if err != nil {
		return err
	}
	for _, c := range []string{
		`ALTER TABLE mailboxes ADD COLUMN auth TEXT NOT NULL DEFAULT 'password'`,
		`ALTER TABLE mailboxes ADD COLUMN client_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mailboxes ADD COLUMN client_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mailboxes ADD COLUMN owner_id INTEGER NOT NULL DEFAULT 0`,
	} {
		_, _ = db.Exec(c)
	}
	// Migrate legacy global-unique email constraint to per-owner uniqueness.
	var ddl string
	_ = db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'mailboxes'`).Scan(&ddl)
	if strings.Contains(ddl, "email TEXT NOT NULL UNIQUE") {
		const cols = `id, owner_id, kind, email, label, host, port, username, secret, auth, client_id, client_secret, active, status, last_error, last_sync, created_at`
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, q := range []string{
			`CREATE TABLE mailboxes_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT, owner_id INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL, email TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT '', host TEXT NOT NULL, port INTEGER NOT NULL, username TEXT NOT NULL,
  secret TEXT NOT NULL DEFAULT '', auth TEXT NOT NULL DEFAULT 'password', client_id TEXT NOT NULL DEFAULT '',
  client_secret TEXT NOT NULL DEFAULT '', active INTEGER NOT NULL DEFAULT 1, status TEXT NOT NULL DEFAULT 'pending',
  last_error TEXT NOT NULL DEFAULT '', last_sync INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
  UNIQUE (owner_id, email))`,
			`INSERT INTO mailboxes_new (` + cols + `) SELECT ` + cols + ` FROM mailboxes`,
			`DROP TABLE mailboxes`,
			`ALTER TABLE mailboxes_new RENAME TO mailboxes`,
		} {
			if _, err := tx.Exec(q); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	for _, c := range []string{
		`ALTER TABLE mailboxes ADD COLUMN mzpanel_token_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mailboxes ADD COLUMN server_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mailboxes ADD COLUMN server_name TEXT NOT NULL DEFAULT ''`,
	} {
		_, _ = db.Exec(c)
	}
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS mzpanel_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_id INTEGER NOT NULL,
  base_url TEXT NOT NULL,
  token TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (owner_id, base_url));`); err != nil {
		return err
	}
	_, _ = db.Exec(`UPDATE mailboxes SET auth = 'oauth' WHERE kind = 'outlook' AND auth = 'password'`)
	return nil
}

// Mailbox represents a connected IMAP/Gmail/Outlook/MZPanel account.
// Secret and ClientSecret are never serialized to JSON.
type Mailbox struct {
	ID             int64  `json:"id"`
	Kind           string `json:"kind"` // gmail | outlook | imap | mzpanel
	Email          string `json:"email"`
	Label          string `json:"label"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	Active         bool   `json:"active"`
	Status         string `json:"status"` // pending | ok | error | needs_attention | paused
	LastError      string `json:"last_error"`
	LastSync       int64  `json:"last_sync"`
	CreatedAt      int64  `json:"created_at"`
	OwnerID        int64  `json:"owner_id"`
	Auth           string `json:"auth"`      // password | oauth | token
	ClientID       string `json:"client_id"` // OAuth app client ID
	Secret         string `json:"-"`         // app password or OAuth refresh token
	ClientSecret   string `json:"-"`
	MZPanelTokenID int64  `json:"-"`                     // shared MZPanel token ID
	ServerID       string `json:"server_id,omitempty"`   // MZPanel server ID
	ServerName     string `json:"server_name,omitempty"` // MZPanel server display name
}

// MZPanelToken stores one MZPanel API token per (owner, base_url), shared by
// all mailboxes connected from that MZPanel instance. Token is never serialized.
type MZPanelToken struct {
	ID        int64  `json:"id"`
	OwnerID   int64  `json:"owner_id"`
	BaseURL   string `json:"base_url"`
	Token     string `json:"-"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

const mailboxCols = `id, owner_id, kind, email, label, host, port, username, secret, auth, client_id, client_secret, active, status, last_error, last_sync, created_at, mzpanel_token_id, server_id, server_name`

func scanMailbox(sc interface{ Scan(...any) error }) (Mailbox, error) {
	var m Mailbox
	err := sc.Scan(&m.ID, &m.OwnerID, &m.Kind, &m.Email, &m.Label, &m.Host, &m.Port, &m.Username, &m.Secret,
		&m.Auth, &m.ClientID, &m.ClientSecret, &m.Active, &m.Status, &m.LastError, &m.LastSync, &m.CreatedAt,
		&m.MZPanelTokenID, &m.ServerID, &m.ServerName)
	return m, err
}

// Mailboxes returns all connected mailboxes ordered by ID.
func (s *Store) Mailboxes(ctx context.Context) ([]Mailbox, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+mailboxCols+` FROM mailboxes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mailbox{}
	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Mailbox loads one mailbox by ID.
func (s *Store) Mailbox(ctx context.Context, id int64) (Mailbox, error) {
	m, err := scanMailbox(s.conn().QueryRowContext(ctx, `SELECT `+mailboxCols+` FROM mailboxes WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// MailboxesOf lists mailboxes owned by owner.
func (s *Store) MailboxesOf(ctx context.Context, owner int64) ([]Mailbox, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+mailboxCols+` FROM mailboxes WHERE owner_id = ? ORDER BY id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mailbox{}
	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MailboxOf loads a mailbox only if it belongs to owner.
func (s *Store) MailboxOf(ctx context.Context, owner, id int64) (Mailbox, error) {
	m, err := scanMailbox(s.conn().QueryRowContext(ctx, `SELECT `+mailboxCols+` FROM mailboxes WHERE id = ? AND owner_id = ?`, id, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// MailboxCount returns the number of mailboxes owned by owner.
func (s *Store) MailboxCount(ctx context.Context, owner int64) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM mailboxes WHERE owner_id = ?`, owner).Scan(&n)
	return n
}

// HasMailbox reports whether owner already connected email.
func (s *Store) HasMailbox(ctx context.Context, owner int64, email string) bool {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM mailboxes WHERE owner_id = ? AND email = ?`, owner, strings.ToLower(email)).Scan(&n)
	return n > 0
}

// SaveMailbox inserts or updates a mailbox for its owner.
func (s *Store) SaveMailbox(ctx context.Context, m Mailbox) (int64, error) {
	var id int64
	if m.Auth == "" {
		m.Auth = "password"
	}
	err := s.conn().QueryRowContext(ctx, `INSERT INTO mailboxes (owner_id, kind, email, label, host, port, username, secret, auth, client_id, client_secret, active, status, created_at, mzpanel_token_id, server_id, server_name)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,1,'pending',?,?,?,?)
 ON CONFLICT(owner_id, email) DO UPDATE SET kind = excluded.kind, host = excluded.host, port = excluded.port, username = excluded.username,
   secret = excluded.secret, auth = excluded.auth, client_id = excluded.client_id, client_secret = excluded.client_secret,
   mzpanel_token_id = excluded.mzpanel_token_id, server_id = excluded.server_id, server_name = excluded.server_name,
   active = 1, status = 'pending', last_error = '',
   label = CASE WHEN excluded.label <> '' THEN excluded.label ELSE mailboxes.label END
 RETURNING id`, m.OwnerID, m.Kind, m.Email, m.Label, m.Host, m.Port, m.Username, m.Secret, m.Auth, m.ClientID, m.ClientSecret, time.Now().Unix(),
		m.MZPanelTokenID, m.ServerID, m.ServerName).Scan(&id)
	if err == nil {
		s.PruneUnusedMZPanelTokens(ctx)
	}
	return id, err
}

// SetMailboxState updates a mailbox's sync status and last error.
func (s *Store) SetMailboxState(ctx context.Context, id int64, status, lastErr string) {
	if status == "ok" {
		_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET status = 'ok', last_error = '', last_sync = ? WHERE id = ?`, time.Now().Unix(), id)
		return
	}
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET status = ?, last_error = ? WHERE id = ?`, status, lastErr, id)
}

// UpdateMailboxLabel updates a mailbox's display label.
func (s *Store) UpdateMailboxLabel(ctx context.Context, id int64, label string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET label = ? WHERE id = ?`, strings.TrimSpace(label), id)
}

// UpdateMailboxActive toggles a mailbox's active flag and status.
func (s *Store) UpdateMailboxActive(ctx context.Context, id int64, active bool) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET active = ?, status = CASE WHEN ? THEN 'pending' ELSE 'paused' END WHERE id = ?`, active, active, id)
}

// UpdateMailboxSecret updates a mailbox's stored secret (e.g. rotated OAuth refresh token).
func (s *Store) UpdateMailboxSecret(ctx context.Context, id int64, secret string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET secret = ? WHERE id = ?`, secret, id)
}

// DeleteMailbox deletes a mailbox, its folder sync cursors, its stored messages,
// and any MZPanel token that is no longer referenced by another mailbox.
func (s *Store) DeleteMailbox(ctx context.Context, id int64) error {
	var tokID int64
	_ = s.conn().QueryRowContext(ctx, `SELECT mzpanel_token_id FROM mailboxes WHERE id = ?`, id).Scan(&tokID)
	for _, q := range []string{
		`DELETE FROM mailbox_folders WHERE mailbox_id = ?`,
		`DELETE FROM messages WHERE mailbox_id = ?`,
		`DELETE FROM mailboxes WHERE id = ?`,
	} {
		if _, err := s.conn().ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	if tokID > 0 {
		_, _ = s.conn().ExecContext(ctx, `DELETE FROM mzpanel_tokens WHERE id = ? AND NOT EXISTS (SELECT 1 FROM mailboxes WHERE mzpanel_token_id = ?)`, tokID, tokID)
	}
	return nil
}

// SaveMZPanelToken upserts an MZPanel API token for (ownerID, baseURL) and
// returns its ID.
func (s *Store) SaveMZPanelToken(ctx context.Context, ownerID int64, baseURL, token string) (int64, error) {
	now := time.Now().Unix()
	var id int64
	err := s.conn().QueryRowContext(ctx, `INSERT INTO mzpanel_tokens (owner_id, base_url, token, created_at, updated_at)
 VALUES (?,?,?,?,?)
 ON CONFLICT(owner_id, base_url) DO UPDATE SET token = excluded.token, updated_at = excluded.updated_at
 RETURNING id`, ownerID, baseURL, token, now, now).Scan(&id)
	return id, err
}

// MZPanelToken loads an MZPanel API token by ID.
func (s *Store) MZPanelToken(ctx context.Context, id int64) (MZPanelToken, error) {
	var t MZPanelToken
	err := s.conn().QueryRowContext(ctx, `SELECT id, owner_id, base_url, token, created_at, updated_at FROM mzpanel_tokens WHERE id = ?`, id).
		Scan(&t.ID, &t.OwnerID, &t.BaseURL, &t.Token, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// MZPanelTokenCount returns the number of stored MZPanel tokens for owner.
func (s *Store) MZPanelTokenCount(ctx context.Context, ownerID int64) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM mzpanel_tokens WHERE owner_id = ?`, ownerID).Scan(&n)
	return n
}

// MailboxesByMZPanelToken returns all mailboxes referencing tokenID.
func (s *Store) MailboxesByMZPanelToken(ctx context.Context, tokenID int64) ([]Mailbox, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+mailboxCols+` FROM mailboxes WHERE mzpanel_token_id = ? ORDER BY id`, tokenID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mailbox{}
	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PruneUnusedMZPanelTokens deletes any MZPanel tokens no longer used by any mailbox.
func (s *Store) PruneUnusedMZPanelTokens(ctx context.Context) {
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM mzpanel_tokens WHERE NOT EXISTS (SELECT 1 FROM mailboxes WHERE mzpanel_token_id = mzpanel_tokens.id)`)
}

// MailboxMessageCount returns the number of stored messages for a mailbox.
func (s *Store) MailboxMessageCount(ctx context.Context, id int64) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE mailbox_id = ?`, id).Scan(&n)
	return n
}

// MailboxFolderState loads the IMAP UIDValidity and LastUID cursor for a folder.
func (s *Store) MailboxFolderState(ctx context.Context, mailboxID int64, folder string) (uidValidity, lastUID uint32, err error) {
	err = s.conn().QueryRowContext(ctx, `SELECT uid_validity, last_uid FROM mailbox_folders WHERE mailbox_id = ? AND folder = ?`,
		mailboxID, folder).Scan(&uidValidity, &lastUID)
	return
}

// SaveMailboxFolderState persists the IMAP UIDValidity and LastUID cursor for a folder.
func (s *Store) SaveMailboxFolderState(ctx context.Context, mailboxID int64, folder string, uidValidity, lastUID uint32) {
	_, _ = s.conn().ExecContext(ctx, `INSERT INTO mailbox_folders (mailbox_id, folder, uid_validity, last_uid) VALUES (?,?,?,?)
 ON CONFLICT(mailbox_id, folder) DO UPDATE SET uid_validity = excluded.uid_validity, last_uid = excluded.last_uid`,
		mailboxID, folder, uidValidity, lastUID)
}
