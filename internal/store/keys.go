package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

// APIKey is the public view of a site or personal API key (never the secret).
type APIKey struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	PerMin     int    `json:"per_min"`
	OwnerID    int64  `json:"owner_id"` // 0 = site key created by admin
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
	Uses       int64  `json:"uses"`
}

func migrateKeys(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS api_keys (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, prefix TEXT NOT NULL,
  per_min INTEGER NOT NULL, created_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0, uses INTEGER NOT NULL DEFAULT 0)`)
	return err
}

// KeyHash returns the hex-encoded SHA-256 hash of an API key secret.
func KeyHash(k string) string { s := sha256.Sum256([]byte(k)); return hex.EncodeToString(s[:]) }

// CreateKey creates a site API key (owner 0) and returns the secret once.
func (s *Store) CreateKey(ctx context.Context, name string, perMin int) (APIKey, string, error) {
	return s.CreateUserKey(ctx, 0, name, perMin)
}

// CreateUserKey creates an API key owned by ownerID and returns the secret once.
func (s *Store) CreateUserKey(ctx context.Context, ownerID int64, name string, perMin int) (APIKey, string, error) {
	secret := "mzt_" + RandHex(20)
	k := APIKey{ID: RandHex(6), Name: name, Prefix: secret[:10], PerMin: perMin, OwnerID: ownerID, CreatedAt: time.Now().Unix()}
	_, err := s.conn().ExecContext(ctx, `INSERT INTO api_keys (id, name, hash, prefix, per_min, owner_id, created_at) VALUES (?,?,?,?,?,?,?)`,
		k.ID, k.Name, KeyHash(secret), k.Prefix, k.PerMin, k.OwnerID, k.CreatedAt)
	return k, secret, err
}

// Keys lists site API keys (owner_id = 0), newest first.
func (s *Store) Keys(ctx context.Context) ([]APIKey, error) {
	return s.KeysOf(ctx, 0)
}

// KeysOf lists API keys belonging to owner, newest first.
func (s *Store) KeysOf(ctx context.Context, owner int64) ([]APIKey, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT id, name, prefix, per_min, created_at, last_used_at, uses FROM api_keys WHERE owner_id = ? ORDER BY created_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k := APIKey{OwnerID: owner}
		if err := rows.Scan(&k.ID, &k.Name, &k.Prefix, &k.PerMin, &k.CreatedAt, &k.LastUsedAt, &k.Uses); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeleteKey revokes an API key by ID.
func (s *Store) DeleteKey(ctx context.Context, id string) bool {
	r, err := s.conn().ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// DeleteKeyOf revokes an API key owned by ownerID.
func (s *Store) DeleteKeyOf(ctx context.Context, id string, ownerID int64) bool {
	r, err := s.conn().ExecContext(ctx, `DELETE FROM api_keys WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n > 0
}

// LookupKeyByHash finds an API key by its SHA-256 hash.
func (s *Store) LookupKeyByHash(ctx context.Context, hash string) (*APIKey, error) {
	var k APIKey
	err := s.conn().QueryRowContext(ctx, `SELECT id, name, prefix, per_min, owner_id FROM api_keys WHERE hash = ?`, hash).
		Scan(&k.ID, &k.Name, &k.Prefix, &k.PerMin, &k.OwnerID)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// BumpKeyUsage increments use count and last_used_at for an API key.
func (s *Store) BumpKeyUsage(ctx context.Context, id string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE api_keys SET uses = uses + 1, last_used_at = ? WHERE id = ?`, time.Now().Unix(), id)
}
