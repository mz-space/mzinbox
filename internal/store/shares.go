package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// ShareLink grants temporary, revocable, read-only access to a scoped subset of
// a user's mail (one mailbox, a group, a tag, or a private temp address) without
// exposing any account credentials.
type ShareLink struct {
	ID           string `json:"id"`
	OwnerID      int64  `json:"-"`
	Label        string `json:"label"`
	Token        string `json:"token,omitempty"` // decrypted only for the owner
	ScopeType    string `json:"scope_type"`      // "mailbox" | "group" | "tag" | "address"
	ScopeValue   string `json:"scope_value"`
	Mode         string `json:"mode"` // "otp_only" | "full"
	ExpiresAt    int64  `json:"expires_at"`
	MaxViews     int    `json:"max_views"` // 0 = unlimited
	Views        int    `json:"views"`
	LastViewedAt int64  `json:"last_viewed_at"`
	RevokedAt    int64  `json:"revoked_at"`
	CreatedAt    int64  `json:"created_at"`
	Status       string `json:"status"` // "active" | "expired" | "exhausted" | "revoked"
}

func migrateShares(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS share_links (
  id TEXT PRIMARY KEY,
  owner_id INTEGER NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  token_hash TEXT UNIQUE NOT NULL,
  token_enc TEXT NOT NULL,
  scope_type TEXT NOT NULL,
  scope_value TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT 'otp_only',
  expires_at INTEGER NOT NULL,
  max_views INTEGER NOT NULL DEFAULT 0,
  views INTEGER NOT NULL DEFAULT 0,
  last_viewed_at INTEGER NOT NULL DEFAULT 0,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS share_links_owner ON share_links(owner_id, created_at DESC);`)
	return err
}

func newShareToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashShareToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func shareStatus(sh *ShareLink, now int64) string {
	if sh.RevokedAt > 0 {
		return "revoked"
	}
	if sh.ExpiresAt > 0 && now >= sh.ExpiresAt {
		return "expired"
	}
	if sh.MaxViews > 0 && sh.Views >= sh.MaxViews {
		return "exhausted"
	}
	return "active"
}

const shareCols = `id, owner_id, label, token_enc, scope_type, scope_value, mode, expires_at, max_views, views, last_viewed_at, revoked_at, created_at`

func (s *Store) scanShare(ctx context.Context, decrypt bool, scan func(...any) error) (ShareLink, error) {
	var sh ShareLink
	var tokEnc string
	if err := scan(&sh.ID, &sh.OwnerID, &sh.Label, &tokEnc, &sh.ScopeType, &sh.ScopeValue,
		&sh.Mode, &sh.ExpiresAt, &sh.MaxViews, &sh.Views, &sh.LastViewedAt, &sh.RevokedAt, &sh.CreatedAt); err != nil {
		return sh, err
	}
	if decrypt && tokEnc != "" {
		if plain, err := s.DecryptSecret(ctx, tokEnc); err == nil {
			sh.Token = plain
		}
	}
	sh.Status = shareStatus(&sh, time.Now().Unix())
	return sh, nil
}

// CreateShareLink creates a new share link and returns it with its raw Token populated.
func (s *Store) CreateShareLink(ctx context.Context, sh ShareLink) (ShareLink, error) {
	tok := newShareToken()
	tokEnc, err := s.EncryptSecret(ctx, tok)
	if err != nil {
		return sh, err
	}
	sh.ID = RandHex(8)
	sh.Token = tok
	sh.Label = strings.TrimSpace(sh.Label)
	sh.ScopeValue = strings.TrimSpace(sh.ScopeValue)
	sh.CreatedAt = time.Now().Unix()
	_, err = s.conn().ExecContext(ctx, `INSERT INTO share_links
 (id, owner_id, label, token_hash, token_enc, scope_type, scope_value, mode, expires_at, max_views, created_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		sh.ID, sh.OwnerID, sh.Label, hashShareToken(tok), tokEnc,
		sh.ScopeType, sh.ScopeValue, sh.Mode, sh.ExpiresAt, sh.MaxViews, sh.CreatedAt)
	if err != nil {
		return sh, err
	}
	sh.Status = shareStatus(&sh, sh.CreatedAt)
	return sh, nil
}

// ShareLinksOf returns all share links created by ownerID (with decrypted tokens for copying).
func (s *Store) ShareLinksOf(ctx context.Context, ownerID int64) ([]ShareLink, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+shareCols+` FROM share_links WHERE owner_id = ? ORDER BY created_at DESC LIMIT 100`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareLink{}
	for rows.Next() {
		sh, err := s.scanShare(ctx, true, rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// ShareLinkByToken looks up a share link by its raw URL token.
func (s *Store) ShareLinkByToken(ctx context.Context, tok string) (ShareLink, error) {
	row := s.conn().QueryRowContext(ctx, `SELECT `+shareCols+` FROM share_links WHERE token_hash = ?`, hashShareToken(tok))
	sh, err := s.scanShare(ctx, false, row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return sh, ErrNotFound
	}
	return sh, err
}

// ConsumeShareView atomically increments views if the link is still active and
// under max_views. Returns false when expired, revoked, or exhausted.
func (s *Store) ConsumeShareView(ctx context.Context, id string) bool {
	now := time.Now().Unix()
	res, err := s.conn().ExecContext(ctx, `UPDATE share_links
 SET views = views + 1, last_viewed_at = ?
 WHERE id = ? AND revoked_at = 0 AND expires_at > ? AND (max_views = 0 OR views < max_views)`,
		now, id, now)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// DeleteShareLink permanently revokes and deletes a share link owned by ownerID.
func (s *Store) DeleteShareLink(ctx context.Context, ownerID int64, id string) bool {
	res, err := s.conn().ExecContext(ctx, `DELETE FROM share_links WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}
