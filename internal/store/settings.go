package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"mzinbox/internal/mailout"
)

// Stat kinds.
const (
	StatCreated  = "addresses_created"
	StatReceived = "messages_received"
	StatRejected = "messages_rejected"
)

// Domain represents one configured receiving domain.
type Domain struct {
	Name      string `json:"name"`
	Active    bool   `json:"active"`
	Public    bool   `json:"public"`
	Default   bool   `json:"default"`
	Via       string `json:"via"`                // "mx" | "cloudflare"
	CFTokenID int64  `json:"cf_token,omitempty"` // Cloudflare token pool entry ID
	CreatedAt int64  `json:"created_at"`
}

// KV reads a string value from the settings key-value table.
func (s *Store) KV(ctx context.Context, key string) string {
	var v string
	_ = s.conn().QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	return v
}

// SetKV writes a key-value entry into the settings table.
func (s *Store) SetKV(ctx context.Context, key, val string) error {
	_, err := s.conn().ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, val)
	return err
}

// DeleteKV deletes a key from the settings table.
func (s *Store) DeleteKV(ctx context.Context, key string) {
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key)
}

// MailOut loads the outbound mail provider configuration.
func (s *Store) MailOut(ctx context.Context) mailout.Config {
	var m mailout.Config
	_ = json.Unmarshal([]byte(s.KV(ctx, "mail_out")), &m)
	return m
}

// SetMailOut persists the outbound mail provider configuration.
func (s *Store) SetMailOut(ctx context.Context, m mailout.Config) error {
	b, _ := json.Marshal(m)
	return s.SetKV(ctx, "mail_out", string(b))
}

func today() string { return time.Now().UTC().Format("2006-01-02") }

// Bump increments today's counter for kind (best effort).
func (s *Store) Bump(ctx context.Context, kind string, n int) {
	_, _ = s.conn().ExecContext(ctx, `INSERT INTO stats (day, kind, n) VALUES (?,?,?)
 ON CONFLICT(day, kind) DO UPDATE SET n = n + excluded.n`, today(), kind, n)
}

// DayStat holds daily counter totals.
type DayStat struct {
	Day      string `json:"day"`
	Created  int    `json:"created"`
	Received int    `json:"received"`
	Rejected int    `json:"rejected"`
}

// Series returns daily counters for the last days, oldest first, with gaps filled.
func (s *Store) Series(ctx context.Context, days int) ([]DayStat, error) {
	from := time.Now().UTC().AddDate(0, 0, -(days - 1))
	rows, err := s.conn().QueryContext(ctx, `SELECT day, kind, n FROM stats WHERE day >= ?`, from.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*DayStat{}
	out := make([]DayStat, days)
	for i := range out {
		d := from.AddDate(0, 0, i).Format("2006-01-02")
		out[i] = DayStat{Day: d}
		by[d] = &out[i]
	}
	for rows.Next() {
		var day, kind string
		var n int
		if err := rows.Scan(&day, &kind, &n); err != nil {
			return nil, err
		}
		if d := by[day]; d != nil {
			switch kind {
			case StatCreated:
				d.Created = n
			case StatReceived:
				d.Received = n
			case StatRejected:
				d.Rejected = n
			}
		}
	}
	return out, rows.Err()
}

// AdminRow represents a message row returned by admin search.
type AdminRow struct {
	Summary
	To string `json:"to"`
}

// Search queries stored messages across recipient, sender, and subject.
func (s *Store) Search(ctx context.Context, q string, limit int) ([]AdminRow, int, error) {
	like := "%" + strings.NewReplacer("%", `\%`, "_", `\_`).Replace(strings.ToLower(q)) + "%"
	where := `WHERE ? = '' OR rcpt LIKE ? ESCAPE '\' OR lower(from_hdr) LIKE ? ESCAPE '\' OR lower(mail_from) LIKE ? ESCAPE '\' OR lower(subject) LIKE ? ESCAPE '\'`
	args := []any{q, like, like, like, like}
	var total int
	if err := s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.conn().QueryContext(ctx, `SELECT id, rcpt, from_hdr, subject, snippet, received_at, size, code FROM messages `+where+
		` ORDER BY received_at DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []AdminRow{}
	for rows.Next() {
		var r AdminRow
		if err := rows.Scan(&r.ID, &r.To, &r.From, &r.Subject, &r.Snippet, &r.ReceivedAt, &r.Size, &r.Code); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// DeleteAny removes a message by ID regardless of inbox.
func (s *Store) DeleteAny(ctx context.Context, id string) (bool, error) {
	r, err := s.conn().ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// DBSize returns the approximate database size in bytes.
func (s *Store) DBSize(ctx context.Context) int64 {
	var pages, size int64
	_ = s.conn().QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages)
	_ = s.conn().QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size)
	return pages * size
}

// DomainCount returns the number of configured domains.
func (s *Store) DomainCount(ctx context.Context) (int, error) {
	var n int
	err := s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM domains`).Scan(&n)
	return n, err
}

// Domains lists all configured domains ordered by default first, then name.
func (s *Store) Domains(ctx context.Context) ([]Domain, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT name, active, public, is_default, created_at, via, cf_token FROM domains ORDER BY is_default DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Domain{}
	for rows.Next() {
		var d Domain
		if err := rows.Scan(&d.Name, &d.Active, &d.Public, &d.Default, &d.CreatedAt, &d.Via, &d.CFTokenID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// InsertDomain inserts a domain row if it does not already exist. Returns true if inserted.
func (s *Store) InsertDomain(ctx context.Context, name string, public, isDefault bool) (bool, error) {
	r, err := s.conn().ExecContext(ctx, `INSERT OR IGNORE INTO domains (name, active, public, is_default, created_at) VALUES (?,1,?,?,?)`,
		name, public, isDefault, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// UpdateDomainFlags updates a domain's active, public, and default flags.
func (s *Store) UpdateDomainFlags(ctx context.Context, name string, active, public, isDefault bool) error {
	if isDefault {
		if _, err := s.conn().ExecContext(ctx, `UPDATE domains SET is_default = 0`); err != nil {
			return err
		}
	}
	_, err := s.conn().ExecContext(ctx, `UPDATE domains SET active = ?, public = ?, is_default = ? WHERE name = ?`,
		active, public, isDefault, name)
	return err
}

// SetDomainVia updates a domain's receiving method and Cloudflare token ID.
func (s *Store) SetDomainVia(ctx context.Context, name, via string, tokenID int64) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE domains SET via = ?, cf_token = ? WHERE name = ?`, via, tokenID, name)
	return err
}

// DeleteDomainRow removes a domain from the domains table.
func (s *Store) DeleteDomainRow(ctx context.Context, name string) error {
	_, err := s.conn().ExecContext(ctx, `DELETE FROM domains WHERE name = ?`, name)
	return err
}

// AssignLegacyMailboxes assigns ownerless mailboxes (owner_id = 0) to the first admin.
func (s *Store) AssignLegacyMailboxes(ctx context.Context) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE mailboxes SET owner_id = (SELECT id FROM users WHERE role = 'admin' ORDER BY id LIMIT 1)
 WHERE owner_id = 0 AND EXISTS (SELECT 1 FROM users WHERE role = 'admin')`)
	return err
}
