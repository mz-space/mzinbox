package store

import (
	"context"
	"strings"
	"time"
)

// CFToken represents one Cloudflare API token in the token pool.
type CFToken struct {
	ID        int64
	Label     string
	Token     string
	CreatedAt int64
}

// CFTokens returns all saved Cloudflare API tokens ordered by ID.
func (s *Store) CFTokens(ctx context.Context) ([]CFToken, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT id, label, token, created_at FROM cf_tokens ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CFToken{}
	for rows.Next() {
		var t CFToken
		if err := rows.Scan(&t.ID, &t.Label, &t.Token, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AddCFToken saves a Cloudflare API token (reusing an identical existing one).
func (s *Store) AddCFToken(ctx context.Context, label, token string) (int64, error) {
	var id int64
	if err := s.conn().QueryRowContext(ctx, `SELECT id FROM cf_tokens WHERE token = ?`, token).Scan(&id); err == nil {
		return id, nil
	}
	r, err := s.conn().ExecContext(ctx, `INSERT INTO cf_tokens (label, token, created_at) VALUES (?,?,?)`, label, token, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// UpdateCFTokenSecret replaces the secret of an existing Cloudflare token.
func (s *Store) UpdateCFTokenSecret(ctx context.Context, id int64, token string) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE cf_tokens SET token = ? WHERE id = ?`, token, id)
	return err
}

// UpdateCFTokenLabel renames a Cloudflare token.
func (s *Store) UpdateCFTokenLabel(ctx context.Context, id int64, label string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE cf_tokens SET label = ? WHERE id = ?`, strings.TrimSpace(label), id)
}

// ReassignDomainCFToken points a domain at another saved Cloudflare token.
func (s *Store) ReassignDomainCFToken(ctx context.Context, domain string, tokenID int64) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE domains SET cf_token = ? WHERE name = ?`, tokenID, domain)
}

// DeleteCFToken clears references to tokenID and removes it from the pool.
func (s *Store) DeleteCFToken(ctx context.Context, id int64) error {
	_, _ = s.conn().ExecContext(ctx, `UPDATE domains SET cf_token = 0 WHERE cf_token = ?`, id)
	_, err := s.conn().ExecContext(ctx, `DELETE FROM cf_tokens WHERE id = ?`, id)
	return err
}
