package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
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
		`ALTER TABLE mailboxes ADD COLUMN group_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mailboxes ADD COLUMN tags TEXT NOT NULL DEFAULT '[]'`,
	} {
		_, _ = db.Exec(c)
	}
	_, _ = db.Exec(`CREATE INDEX IF NOT EXISTS idx_mailboxes_owner_group ON mailboxes(owner_id, group_name)`)
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS mzpanel_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_id INTEGER NOT NULL,
  base_url TEXT NOT NULL,
  token TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (owner_id, base_url));
CREATE TABLE IF NOT EXISTS mailbox_groups (
  owner_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  color TEXT NOT NULL DEFAULT '#10b981',
  icon TEXT NOT NULL DEFAULT 'folder',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (owner_id, name));
CREATE TABLE IF NOT EXISTS mailbox_tags (
  owner_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  color TEXT NOT NULL DEFAULT '#6366f1',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (owner_id, name));`); err != nil {
		return err
	}
	_, _ = db.Exec(`UPDATE mailboxes SET auth = 'oauth' WHERE kind = 'outlook' AND auth = 'password'`)
	return nil
}

// Mailbox represents a connected IMAP/Gmail/Outlook/MZPanel account.
// Secret and ClientSecret are never serialized to JSON.
type Mailbox struct {
	ID             int64    `json:"id"`
	Kind           string   `json:"kind"` // gmail | outlook | imap | mzpanel
	Email          string   `json:"email"`
	Label          string   `json:"label"`
	Group          string   `json:"group"`
	Tags           []string `json:"tags"`
	Host           string   `json:"host"`
	Port           int      `json:"port"`
	Username       string   `json:"username"`
	Active         bool     `json:"active"`
	Status         string   `json:"status"` // pending | ok | error | needs_attention | paused
	LastError      string   `json:"last_error"`
	LastSync       int64    `json:"last_sync"`
	CreatedAt      int64    `json:"created_at"`
	OwnerID        int64    `json:"owner_id"`
	Auth           string   `json:"auth"`      // password | oauth | token
	ClientID       string   `json:"client_id"` // OAuth app client ID
	Secret         string   `json:"-"`         // app password or OAuth refresh token
	ClientSecret   string   `json:"-"`
	MZPanelTokenID int64    `json:"-"`                     // shared MZPanel token ID
	ServerID       string   `json:"server_id,omitempty"`   // MZPanel server ID
	ServerName     string   `json:"server_name,omitempty"` // MZPanel server display name
}

// NormalizeGroup trims and caps a mailbox group name.
func NormalizeGroup(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 48 {
		s = strings.TrimSpace(s[:48])
	}
	return s
}

// NormalizeTags cleans, lowercases, deduplicates, and caps a list of mailbox tags.
func NormalizeTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		for _, part := range strings.Split(raw, ",") {
			t := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "#")))
			if t == "" {
				continue
			}
			if len(t) > 32 {
				t = t[:32]
			}
			if seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
			if len(out) >= 16 {
				return out
			}
		}
	}
	return out
}

func encodeTags(tags []string) string {
	norm := NormalizeTags(tags)
	b, _ := json.Marshal(norm)
	return string(b)
}

func decodeTags(raw string) []string {
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil || tags == nil {
		return []string{}
	}
	return NormalizeTags(tags)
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

const mailboxCols = `id, owner_id, kind, email, label, group_name, tags, host, port, username, secret, auth, client_id, client_secret, active, status, last_error, last_sync, created_at, mzpanel_token_id, server_id, server_name`

func scanMailbox(sc interface{ Scan(...any) error }) (Mailbox, error) {
	var m Mailbox
	var tagsRaw string
	err := sc.Scan(&m.ID, &m.OwnerID, &m.Kind, &m.Email, &m.Label, &m.Group, &tagsRaw, &m.Host, &m.Port, &m.Username, &m.Secret,
		&m.Auth, &m.ClientID, &m.ClientSecret, &m.Active, &m.Status, &m.LastError, &m.LastSync, &m.CreatedAt,
		&m.MZPanelTokenID, &m.ServerID, &m.ServerName)
	m.Tags = decodeTags(tagsRaw)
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
	m.Group = NormalizeGroup(m.Group)
	tagsJSON := encodeTags(m.Tags)
	err := s.conn().QueryRowContext(ctx, `INSERT INTO mailboxes (owner_id, kind, email, label, group_name, tags, host, port, username, secret, auth, client_id, client_secret, active, status, created_at, mzpanel_token_id, server_id, server_name)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,1,'pending',?,?,?,?)
 ON CONFLICT(owner_id, email) DO UPDATE SET kind = excluded.kind, host = excluded.host, port = excluded.port, username = excluded.username,
   secret = excluded.secret, auth = excluded.auth, client_id = excluded.client_id, client_secret = excluded.client_secret,
   mzpanel_token_id = excluded.mzpanel_token_id, server_id = excluded.server_id, server_name = excluded.server_name,
   active = 1, status = 'pending', last_error = '',
   label = CASE WHEN excluded.label <> '' THEN excluded.label ELSE mailboxes.label END,
   group_name = CASE WHEN excluded.group_name <> '' THEN excluded.group_name ELSE mailboxes.group_name END,
   tags = CASE WHEN excluded.tags <> '[]' THEN excluded.tags ELSE mailboxes.tags END
 RETURNING id`, m.OwnerID, m.Kind, m.Email, m.Label, m.Group, tagsJSON, m.Host, m.Port, m.Username, m.Secret, m.Auth, m.ClientID, m.ClientSecret, time.Now().Unix(),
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

// UpdateMailboxGroup updates a mailbox's group name (empty clears the group).
func (s *Store) UpdateMailboxGroup(ctx context.Context, id int64, group string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET group_name = ? WHERE id = ?`, NormalizeGroup(group), id)
}

// UpdateMailboxTags replaces a mailbox's tag list.
func (s *Store) UpdateMailboxTags(ctx context.Context, id int64, tags []string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET tags = ? WHERE id = ?`, encodeTags(tags), id)
}

// MailboxGroupMeta stores visual metadata (color, icon) for a user's mailbox group.
type MailboxGroupMeta struct {
	Name  string `json:"name"`
	Color string `json:"color"`
	Icon  string `json:"icon"`
	Count int    `json:"count"`
}

// MailboxTagMeta stores visual metadata (color) for a user's mailbox tag.
type MailboxTagMeta struct {
	Name  string `json:"name"`
	Color string `json:"color"`
	Count int    `json:"count"`
}

var allowedGroupIcons = map[string]bool{
	"folder": true, "briefcase": true, "megaphone": true, "users": true,
	"shield": true, "globe": true, "star": true, "zap": true,
	"code": true, "shopping": true, "heart": true, "layers": true,
	"server": true, "cloud": true, "mail": true, "sparkles": true,
}

// NormalizeColor validates a #rrggbb hex color or returns fallback.
func NormalizeColor(c, fallback string) string {
	c = strings.TrimSpace(c)
	if len(c) == 7 && c[0] == '#' {
		ok := true
		for _, r := range c[1:] {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				ok = false
				break
			}
		}
		if ok {
			return strings.ToLower(c)
		}
	}
	return fallback
}

// NormalizeGroupIcon validates an icon identifier or returns "folder".
func NormalizeGroupIcon(ic string) string {
	ic = strings.ToLower(strings.TrimSpace(ic))
	if allowedGroupIcons[ic] {
		return ic
	}
	return "folder"
}

// SaveMailboxGroup creates or updates a user's mailbox group definition.
func (s *Store) SaveMailboxGroup(ctx context.Context, ownerID int64, name, color, icon string) error {
	name = NormalizeGroup(name)
	if name == "" {
		return errors.New("group name is required")
	}
	color = NormalizeColor(color, "#10b981")
	icon = NormalizeGroupIcon(icon)
	_, err := s.conn().ExecContext(ctx, `INSERT INTO mailbox_groups (owner_id, name, color, icon, created_at)
 VALUES (?,?,?,?,?)
 ON CONFLICT(owner_id, name) DO UPDATE SET color = excluded.color, icon = excluded.icon`,
		ownerID, name, color, icon, time.Now().Unix())
	return err
}

// DeleteMailboxGroup deletes a group definition and ungroups its mailboxes.
func (s *Store) DeleteMailboxGroup(ctx context.Context, ownerID int64, name string) {
	name = NormalizeGroup(name)
	if name == "" {
		return
	}
	_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET group_name = '' WHERE owner_id = ? AND group_name = ?`, ownerID, name)
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM mailbox_groups WHERE owner_id = ? AND name = ?`, ownerID, name)
}

// MailboxGroupMetas lists all explicitly defined groups for ownerID.
func (s *Store) MailboxGroupMetas(ctx context.Context, ownerID int64) map[string]MailboxGroupMeta {
	out := map[string]MailboxGroupMeta{}
	rows, err := s.conn().QueryContext(ctx, `SELECT name, color, icon FROM mailbox_groups WHERE owner_id = ?`, ownerID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var g MailboxGroupMeta
		if rows.Scan(&g.Name, &g.Color, &g.Icon) == nil {
			g.Color = NormalizeColor(g.Color, "#10b981")
			g.Icon = NormalizeGroupIcon(g.Icon)
			out[g.Name] = g
		}
	}
	return out
}

// SaveMailboxTag creates or updates a user's mailbox tag definition.
func (s *Store) SaveMailboxTag(ctx context.Context, ownerID int64, name, color string) error {
	ts := NormalizeTags([]string{name})
	if len(ts) == 0 {
		return errors.New("tag name is required")
	}
	color = NormalizeColor(color, "#6366f1")
	_, err := s.conn().ExecContext(ctx, `INSERT INTO mailbox_tags (owner_id, name, color, created_at)
 VALUES (?,?,?,?)
 ON CONFLICT(owner_id, name) DO UPDATE SET color = excluded.color`,
		ownerID, ts[0], color, time.Now().Unix())
	return err
}

// RenameMailboxTag renames (or removes when to == "") a tag across all of owner's mailboxes and updates its metadata.
func (s *Store) RenameMailboxTag(ctx context.Context, ownerID int64, from, to, color string) {
	fs := NormalizeTags([]string{from})
	if len(fs) == 0 {
		return
	}
	f := fs[0]
	ts := NormalizeTags([]string{to})
	t := ""
	if len(ts) > 0 {
		t = ts[0]
	}
	// Preserve existing color if caller didn't pass one.
	if color == "" {
		var cur string
		if s.conn().QueryRowContext(ctx, `SELECT color FROM mailbox_tags WHERE owner_id = ? AND name = ?`, ownerID, f).Scan(&cur) == nil && cur != "" {
			color = cur
		}
	}
	mbs, err := s.MailboxesOf(ctx, ownerID)
	if err == nil {
		for _, m := range mbs {
			if !slices.Contains(m.Tags, f) {
				continue
			}
			next := make([]string, 0, len(m.Tags))
			for _, tg := range m.Tags {
				if tg == f {
					if t != "" {
						next = append(next, t)
					}
				} else {
					next = append(next, tg)
				}
			}
			s.UpdateMailboxTags(ctx, m.ID, next)
		}
	}
	if t == "" {
		_, _ = s.conn().ExecContext(ctx, `DELETE FROM mailbox_tags WHERE owner_id = ? AND name = ?`, ownerID, f)
		return
	}
	if f != t {
		_, _ = s.conn().ExecContext(ctx, `DELETE FROM mailbox_tags WHERE owner_id = ? AND name = ?`, ownerID, f)
	}
	_ = s.SaveMailboxTag(ctx, ownerID, t, color)
}

// DeleteMailboxTag removes a tag definition and strips it from all of owner's mailboxes.
func (s *Store) DeleteMailboxTag(ctx context.Context, ownerID int64, name string) {
	s.RenameMailboxTag(ctx, ownerID, name, "", "")
}

// MailboxTagMetas lists all explicitly defined tags for ownerID.
func (s *Store) MailboxTagMetas(ctx context.Context, ownerID int64) map[string]MailboxTagMeta {
	out := map[string]MailboxTagMeta{}
	rows, err := s.conn().QueryContext(ctx, `SELECT name, color FROM mailbox_tags WHERE owner_id = ?`, ownerID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var tg MailboxTagMeta
		if rows.Scan(&tg.Name, &tg.Color) == nil {
			tg.Color = NormalizeColor(tg.Color, "#6366f1")
			out[tg.Name] = tg
		}
	}
	return out
}

// RenameMailboxGroup renames (or clears, when to is empty) a group across owner's mailboxes and metadata.
func (s *Store) RenameMailboxGroup(ctx context.Context, ownerID int64, from, to string) {
	from = NormalizeGroup(from)
	to = NormalizeGroup(to)
	if from == "" {
		return
	}
	var color, icon string
	_ = s.conn().QueryRowContext(ctx, `SELECT color, icon FROM mailbox_groups WHERE owner_id = ? AND name = ?`, ownerID, from).Scan(&color, &icon)
	if from != to {
		_, _ = s.conn().ExecContext(ctx, `UPDATE mailboxes SET group_name = ? WHERE owner_id = ? AND group_name = ?`, to, ownerID, from)
		_, _ = s.conn().ExecContext(ctx, `DELETE FROM mailbox_groups WHERE owner_id = ? AND name = ?`, ownerID, from)
		if to != "" {
			_ = s.SaveMailboxGroup(ctx, ownerID, to, color, icon)
		}
	}
}

// UnifiedInboxFilter selects messages across a user's connected mailboxes.
type UnifiedInboxFilter struct {
	MailboxID int64  // >0 restricts to one mailbox
	Group     string // "" = any, "__ungrouped__" = ungrouped, else exact group name
	Tag       string // non-empty restricts to mailboxes carrying this tag
	Kind      string // optional provider filter: gmail | outlook | imap | mzpanel
	Query     string // case-insensitive substring search across sender, subject, snippet, rcpt, code, mailbox meta
	HasCode   bool   // only messages with extracted code or link
	Limit     int    // default 100, capped at 300
}

// UnifiedSummary extends Summary with the originating connected mailbox's metadata.
type UnifiedSummary struct {
	Summary
	MailboxID    int64    `json:"mailbox_id"`
	MailboxEmail string   `json:"mailbox_email"`
	MailboxLabel string   `json:"mailbox_label,omitempty"`
	MailboxGroup string   `json:"mailbox_group,omitempty"`
	MailboxTags  []string `json:"mailbox_tags,omitempty"`
	MailboxKind  string   `json:"mailbox_kind,omitempty"`
}

// UnifiedInbox lists recent messages across all (or filtered) connected mailboxes owned by ownerID.
func (s *Store) UnifiedInbox(ctx context.Context, ownerID int64, f UnifiedInboxFilter) ([]UnifiedSummary, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 300 {
		limit = 300
	}
	where := []string{"mb.owner_id = ?"}
	args := []any{ownerID}
	if f.MailboxID > 0 {
		where = append(where, "msg.mailbox_id = ?")
		args = append(args, f.MailboxID)
	}
	if f.Group == "__ungrouped__" {
		where = append(where, "mb.group_name = ''")
	} else if g := NormalizeGroup(f.Group); g != "" {
		where = append(where, "mb.group_name = ?")
		args = append(args, g)
	}
	if k := strings.ToLower(strings.TrimSpace(f.Kind)); k != "" {
		where = append(where, "mb.kind = ?")
		args = append(args, k)
	}
	if f.HasCode {
		where = append(where, "(msg.code <> '' OR msg.link <> '')")
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		like := "%" + q + "%"
		where = append(where, `(LOWER(msg.from_hdr) LIKE ? OR LOWER(msg.subject) LIKE ? OR LOWER(msg.snippet) LIKE ? OR LOWER(msg.rcpt) LIKE ? OR LOWER(msg.code) LIKE ? OR LOWER(mb.email) LIKE ? OR LOWER(mb.label) LIKE ? OR LOWER(mb.group_name) LIKE ? OR LOWER(mb.server_name) LIKE ? OR LOWER(mb.tags) LIKE ?)`)
		for range 10 {
			args = append(args, like)
		}
	}
	wantTag := ""
	if ts := NormalizeTags([]string{f.Tag}); len(ts) > 0 {
		wantTag = ts[0]
		// Pre-filter in SQL then exact-verify decoded slice below.
		where = append(where, `LOWER(mb.tags) LIKE ?`)
		args = append(args, `%"`+wantTag+`"%`)
	}
	sqlLimit := limit
	if wantTag != "" {
		sqlLimit = limit * 2
	}
	args = append(args, sqlLimit)
	q := `SELECT msg.id, msg.from_hdr, msg.subject, msg.snippet, msg.received_at, msg.size, msg.html_body <> '', msg.files, msg.code, msg.link, msg.pinned_at, msg.rcpt,
 mb.id, mb.email, mb.label, mb.group_name, mb.tags, mb.kind
 FROM messages msg
 JOIN mailboxes mb ON msg.mailbox_id = mb.id
 WHERE ` + strings.Join(where, " AND ") + `
 ORDER BY msg.received_at DESC, msg.rowid DESC
 LIMIT ?`
	rows, err := s.conn().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnifiedSummary{}
	for rows.Next() {
		var u UnifiedSummary
		var files, tagsRaw string
		if err := rows.Scan(&u.ID, &u.From, &u.Subject, &u.Snippet, &u.ReceivedAt, &u.Size, &u.HasHTML, &files, &u.Code, &u.Link, &u.PinnedAt, &u.To,
			&u.MailboxID, &u.MailboxEmail, &u.MailboxLabel, &u.MailboxGroup, &tagsRaw, &u.MailboxKind); err != nil {
			return nil, err
		}
		tags := decodeTags(tagsRaw)
		if wantTag != "" && !slices.Contains(tags, wantTag) {
			continue
		}
		var fl []Attachment
		_ = json.Unmarshal([]byte(files), &fl)
		u.Attachments = len(fl)
		u.Pinned = u.PinnedAt > 0
		u.MailboxTags = tags
		out = append(out, u)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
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

// MailboxMessageCountsOf returns stored message counts keyed by mailbox_id for
// all mailboxes belonging to ownerID in a single SQL query (avoids N+1 queries).
func (s *Store) MailboxMessageCountsOf(ctx context.Context, ownerID int64) map[int64]int {
	out := map[int64]int{}
	rows, err := s.conn().QueryContext(ctx, `SELECT m.mailbox_id, COUNT(*)
 FROM messages m
 JOIN mailboxes mb ON mb.id = m.mailbox_id
 WHERE mb.owner_id = ?
 GROUP BY m.mailbox_id`, ownerID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if rows.Scan(&id, &n) == nil {
			out[id] = n
		}
	}
	return out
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
