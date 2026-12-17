package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

func migrateAccountAPI(db *sql.DB) error {
	_, _ = db.Exec(`ALTER TABLE api_keys ADD COLUMN owner_id INTEGER NOT NULL DEFAULT 0`)
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS user_addresses (
  user_id INTEGER NOT NULL, address TEXT NOT NULL, private INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, last_used INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, address));
CREATE INDEX IF NOT EXISTS user_addresses_private ON user_addresses(address) WHERE private = 1;
CREATE INDEX IF NOT EXISTS api_keys_owner ON api_keys(owner_id);`)
	return err
}

// UserAddress represents an address in a user's saved history.
type UserAddress struct {
	Address   string `json:"address"`
	Private   bool   `json:"private"`
	CreatedAt int64  `json:"created_at"`
	LastUsed  int64  `json:"last_used"`
	Messages  int    `json:"messages"`
}

// RememberAddress adds addr to the user's history or bumps its last_used timestamp.
func (s *Store) RememberAddress(ctx context.Context, uid int64, addr string) {
	now := time.Now().Unix()
	_, _ = s.conn().ExecContext(ctx, `INSERT INTO user_addresses (user_id, address, created_at, last_used) VALUES (?,?,?,?)
 ON CONFLICT(user_id, address) DO UPDATE SET last_used = excluded.last_used`, uid, addr, now, now)
}

// UserAddresses returns a user's saved addresses ordered by most recently used.
func (s *Store) UserAddresses(ctx context.Context, uid int64) ([]UserAddress, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT a.address, a.private, a.created_at, a.last_used,
 (SELECT COUNT(*) FROM messages m WHERE m.mailbox_id = 0 AND m.rcpt = a.address)
 FROM user_addresses a WHERE a.user_id = ? ORDER BY a.last_used DESC LIMIT 500`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserAddress{}
	for rows.Next() {
		var a UserAddress
		if err := rows.Scan(&a.Address, &a.Private, &a.CreatedAt, &a.LastUsed, &a.Messages); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// InHistory reports whether addr is in uid's saved address history.
func (s *Store) InHistory(ctx context.Context, uid int64, addr string) bool {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM user_addresses WHERE user_id = ? AND address = ?`, uid, addr).Scan(&n)
	return n > 0
}

// PrivateOwner returns the user ID owning private address addr, or 0 if public.
func (s *Store) PrivateOwner(ctx context.Context, addr string) int64 {
	var uid int64
	_ = s.conn().QueryRowContext(ctx, `SELECT user_id FROM user_addresses WHERE address = ? AND private = 1 LIMIT 1`, addr).Scan(&uid)
	return uid
}

// PrivateCount returns how many private addresses uid currently holds.
func (s *Store) PrivateCount(ctx context.Context, uid int64) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM user_addresses WHERE user_id = ? AND private = 1`, uid).Scan(&n)
	return n
}

// SetAddressPrivate updates the private flag on a user's saved address.
func (s *Store) SetAddressPrivate(ctx context.Context, uid int64, addr string, private bool) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE user_addresses SET private = ? WHERE user_id = ? AND address = ?`, private, uid, addr)
}

// DeleteUserAddress removes an address from uid's history.
func (s *Store) DeleteUserAddress(ctx context.Context, uid int64, addr string) {
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM user_addresses WHERE user_id = ? AND address = ?`, uid, strings.ToLower(addr))
}

// LogAddress records which IP created addr (pruned after 90 days).
func (s *Store) LogAddress(ctx context.Context, addr, ip string) {
	_, _ = s.conn().ExecContext(ctx, `INSERT INTO address_log (address, ip, created_at) VALUES (?,?,?)`, addr, ip, time.Now().Unix())
}

// UsedByOther reports whether another IP took addr within the last days.
func (s *Store) UsedByOther(ctx context.Context, addr, ip string, days int) bool {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM address_log WHERE address = ? AND ip <> ? AND created_at > ?`,
		addr, ip, time.Now().AddDate(0, 0, -days).Unix()).Scan(&n)
	return n > 0
}

// PruneLog drops address_log rows older than 90 days.
func (s *Store) PruneLog(ctx context.Context) {
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM address_log WHERE created_at < ?`, time.Now().AddDate(0, 0, -90).Unix())
}

// NameInUse reports whether any address with local part name was handed out or
// received mail within the window.
func (s *Store) NameInUse(ctx context.Context, name string, within time.Duration) bool {
	since := time.Now().Add(-within).Unix()
	pat := strings.NewReplacer("%", `\%`, "_", `\_`).Replace(name) + "@%"
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM address_log WHERE address LIKE ? ESCAPE '\' AND created_at > ?)
 + (SELECT COUNT(*) FROM messages WHERE rcpt LIKE ? ESCAPE '\')`, pat, since, pat).Scan(&n)
	return n > 0
}
