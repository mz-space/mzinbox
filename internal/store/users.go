package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const recoveryCount = 10

func migrateUsers(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  email TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  pass_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'user',
  status TEXT NOT NULL DEFAULT 'active',
  created_at INTEGER NOT NULL,
  last_login_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS recovery_codes (
  user_id INTEGER NOT NULL, code_hash TEXT NOT NULL, used_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, code_hash));
CREATE TABLE IF NOT EXISTS reset_tokens (
  token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL, expires_at INTEGER NOT NULL);`)
	if err != nil {
		return err
	}
	_, _ = db.Exec(`ALTER TABLE users ADD COLUMN private_default TEXT NOT NULL DEFAULT 'all'`)
	return nil
}

// User represents a registered account. PassHash is never serialized to JSON.
type User struct {
	ID             int64  `json:"id"`
	Email          string `json:"email"`
	Name           string `json:"name"`
	Role           string `json:"role"`            // user | admin
	Status         string `json:"status"`          // active | disabled
	PrivateDefault string `json:"private_default"` // all | last | group:<name> | tag:<name> | mailbox:<id>
	CreatedAt      int64  `json:"created_at"`
	LastLoginAt    int64  `json:"last_login_at"`
	PassHash       string `json:"-"`
}

// IsAdmin reports whether u is an active administrator.
func (u *User) IsAdmin() bool { return u != nil && u.Role == "admin" && u.Status == "active" }

const userCols = `id, email, name, role, status, private_default, created_at, last_login_at, pass_hash`

func scanUser(sc interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	if err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Status, &u.PrivateDefault, &u.CreatedAt, &u.LastLoginAt, &u.PassHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if u.PrivateDefault == "" {
		u.PrivateDefault = "all"
	}
	return u, nil
}

// UserByID loads a user by primary key.
func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return scanUser(s.conn().QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

// UserByEmail loads a user by normalized email address.
func (s *Store) UserByEmail(ctx context.Context, email string) (*User, error) {
	return scanUser(s.conn().QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE email = ?`, NormEmail(email)))
}

// FirstAdmin returns the oldest admin user.
func (s *Store) FirstAdmin(ctx context.Context) (*User, error) {
	return scanUser(s.conn().QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE role = 'admin' ORDER BY id LIMIT 1`))
}

// Users returns all users ordered by ID.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// AdminCount returns the number of active administrators.
func (s *Store) AdminCount(ctx context.Context) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND status = 'active'`).Scan(&n)
	return n
}

// ErrEmailTaken is returned when creating a user with an already-registered email.
var ErrEmailTaken = errors.New("an account with that email already exists")

// NormEmail normalizes an email address for lookup and storage.
func NormEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// HashPassword validates length and hashes a password with bcrypt.
func HashPassword(pw string) (string, error) {
	if len(pw) < 10 || len(pw) > 128 {
		return "", errors.New("use 10–128 characters")
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// CreateUser inserts a new user with an already-hashed password.
func (s *Store) CreateUser(ctx context.Context, email, name, hash, role string) (*User, error) {
	email = NormEmail(email)
	r, err := s.conn().ExecContext(ctx, `INSERT OR IGNORE INTO users (email, name, pass_hash, role, status, created_at) VALUES (?,?,?,?,'active',?)`,
		email, strings.TrimSpace(name), hash, role, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil, ErrEmailTaken
	}
	id, _ := r.LastInsertId()
	return s.UserByID(ctx, id)
}

// SetUserPassword updates a user's password hash.
func (s *Store) SetUserPassword(ctx context.Context, id int64, hash string) error {
	_, err := s.conn().ExecContext(ctx, `UPDATE users SET pass_hash = ? WHERE id = ?`, hash, id)
	return err
}

// TouchUserLogin records the current unix timestamp as the user's last login.
func (s *Store) TouchUserLogin(ctx context.Context, id int64) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, time.Now().Unix(), id)
}

// UpdateUserName updates a user's display name.
func (s *Store) UpdateUserName(ctx context.Context, id int64, name string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE users SET name = ? WHERE id = ?`, strings.TrimSpace(name), id)
}

// NormalizePrivateDefault sanitizes a user's default /private inbox preference.
func NormalizePrivateDefault(v string) string {
	v = strings.TrimSpace(v)
	switch {
	case v == "" || v == "all":
		return "all"
	case v == "last":
		return "last"
	case strings.HasPrefix(v, "group:"):
		g := NormalizeGroup(strings.TrimPrefix(v, "group:"))
		if g == "" {
			return "all"
		}
		return "group:" + g
	case strings.HasPrefix(v, "tag:"):
		ts := NormalizeTags([]string{strings.TrimPrefix(v, "tag:")})
		if len(ts) == 0 {
			return "all"
		}
		return "tag:" + ts[0]
	case strings.HasPrefix(v, "mailbox:"):
		idStr := strings.TrimSpace(strings.TrimPrefix(v, "mailbox:"))
		if idStr == "" {
			return "all"
		}
		for _, r := range idStr {
			if r < '0' || r > '9' {
				return "all"
			}
		}
		return "mailbox:" + idStr
	default:
		return "all"
	}
}

// UpdateUserPrivateDefault updates a user's preferred default /private view.
func (s *Store) UpdateUserPrivateDefault(ctx context.Context, id int64, val string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE users SET private_default = ? WHERE id = ?`, NormalizePrivateDefault(val), id)
}

// UpdateUserRole updates a user's role.
func (s *Store) UpdateUserRole(ctx context.Context, id int64, role string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE users SET role = ? WHERE id = ?`, role, id)
}

// UpdateUserStatus updates a user's status.
func (s *Store) UpdateUserStatus(ctx context.Context, id int64, status string) {
	_, _ = s.conn().ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, id)
}

// DeleteUser removes a user and their recovery codes, reset tokens, and MZPanel tokens.
func (s *Store) DeleteUser(ctx context.Context, id int64) {
	for _, q := range []string{
		`DELETE FROM recovery_codes WHERE user_id = ?`,
		`DELETE FROM reset_tokens WHERE user_id = ?`,
		`DELETE FROM mzpanel_tokens WHERE owner_id = ?`,
		`DELETE FROM users WHERE id = ?`,
	} {
		_, _ = s.conn().ExecContext(ctx, q, id)
	}
}

// MailboxCountsByOwner returns the number of connected mailboxes per owner ID.
func (s *Store) MailboxCountsByOwner(ctx context.Context) map[int64]int {
	counts := map[int64]int{}
	rows, err := s.conn().QueryContext(ctx, `SELECT owner_id, COUNT(*) FROM mailboxes GROUP BY owner_id`)
	if err != nil {
		return counts
	}
	defer rows.Close()
	for rows.Next() {
		var oid int64
		var n int
		if rows.Scan(&oid, &n) == nil {
			counts[oid] = n
		}
	}
	return counts
}

func shaLower(s string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(s))))
	return hex.EncodeToString(h[:])
}

// NewRecoveryCodes replaces a user's recovery codes and returns the plaintext codes once.
func (s *Store) NewRecoveryCodes(ctx context.Context, uid int64) ([]string, error) {
	if _, err := s.conn().ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, uid); err != nil {
		return nil, err
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	codes := make([]string, recoveryCount)
	for i := range codes {
		b := make([]byte, 5)
		_, _ = rand.Read(b)
		c := strings.ToLower(enc.EncodeToString(b))
		codes[i] = c[:4] + "-" + c[4:]
		if _, err := s.conn().ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?,?)`, uid, shaLower(codes[i])); err != nil {
			return nil, err
		}
	}
	return codes, nil
}

// UseRecoveryCode atomically consumes one unused recovery code for uid.
func (s *Store) UseRecoveryCode(ctx context.Context, uid int64, code string) bool {
	r, err := s.conn().ExecContext(ctx, `UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at = 0`,
		time.Now().Unix(), uid, shaLower(strings.ReplaceAll(code, " ", "")))
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n == 1
}

// RecoveryLeft returns how many unused recovery codes remain for uid.
func (s *Store) RecoveryLeft(ctx context.Context, uid int64) int {
	var n int
	_ = s.conn().QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at = 0`, uid).Scan(&n)
	return n
}

// NewResetToken creates a one-time password-reset token valid for ttl.
func (s *Store) NewResetToken(ctx context.Context, uid int64, ttl time.Duration) (string, error) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	_, _ = s.conn().ExecContext(ctx, `DELETE FROM reset_tokens WHERE user_id = ? OR expires_at < ?`, uid, time.Now().Unix())
	_, err := s.conn().ExecContext(ctx, `INSERT INTO reset_tokens (token_hash, user_id, expires_at) VALUES (?,?,?)`,
		shaLower(tok), uid, time.Now().Add(ttl).Unix())
	return tok, err
}

// UseResetToken returns the user ID for tok and consumes it atomically.
func (s *Store) UseResetToken(ctx context.Context, tok string) (int64, bool) {
	var uid int64
	err := s.conn().QueryRowContext(ctx, `DELETE FROM reset_tokens WHERE token_hash = ? AND expires_at >= ? RETURNING user_id`,
		shaLower(tok), time.Now().Unix()).Scan(&uid)
	return uid, err == nil
}
