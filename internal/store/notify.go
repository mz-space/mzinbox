package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// NotifyRule configures an outbound push/alert channel (Telegram, Discord,
// Slack, or custom Webhook) with optional scope, sender, and keyword filters.
type NotifyRule struct {
	ID           int64    `json:"id"`
	OwnerID      int64    `json:"-"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`                   // "telegram" | "discord" | "slack" | "webhook"
	Enabled      bool     `json:"enabled"`
	Target       string   `json:"-"`                      // decrypted URL or JSON {"bot_token","chat_id"}
	TargetHint   string   `json:"target_hint"`            // masked preview shown in UI
	Secret       string   `json:"-"`                      // optional decrypted HMAC signing secret
	HasSecret    bool     `json:"has_secret"`
	ScopeType    string   `json:"scope_type"`             // "all" | "group" | "tag" | "mailbox" | "addresses"
	ScopeValue   string   `json:"scope_value"`            // group name, tag name, or mailbox ID
	Trigger      string   `json:"trigger"`                // "all" | "codes" | "keywords" | "codes_or_keywords"
	Keywords     []string `json:"keywords"`               // watchlist keywords (lowercase)
	SenderFilter string   `json:"sender_filter"`          // comma-separated domains/emails (optional)
	SentCount    int      `json:"sent_count"`
	LastSentAt   int64    `json:"last_sent_at"`
	LastError    string   `json:"last_error"`
	CreatedAt    int64    `json:"created_at"`
}

func migrateNotify(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS notify_rules (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_id INTEGER NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  target TEXT NOT NULL,
  target_hint TEXT NOT NULL DEFAULT '',
  secret TEXT NOT NULL DEFAULT '',
  scope_type TEXT NOT NULL DEFAULT 'all',
  scope_value TEXT NOT NULL DEFAULT '',
  trigger TEXT NOT NULL DEFAULT 'codes_or_keywords',
  keywords TEXT NOT NULL DEFAULT '[]',
  sender_filter TEXT NOT NULL DEFAULT '',
  sent_count INTEGER NOT NULL DEFAULT 0,
  last_sent_at INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS notify_rules_owner ON notify_rules(owner_id, enabled);`)
	return err
}

// MaskNotifyTarget produces a safe, non-secret display hint for UI lists.
func MaskNotifyTarget(kind, target string) string {
	switch kind {
	case "telegram":
		var tg struct {
			BotToken string `json:"bot_token"`
			ChatID   string `json:"chat_id"`
		}
		if json.Unmarshal([]byte(target), &tg) == nil && tg.ChatID != "" {
			cid := strings.TrimSpace(tg.ChatID)
			if len(cid) > 4 {
				return "Telegram chat …" + cid[len(cid)-4:]
			}
			return "Telegram chat " + cid
		}
		return "Telegram"
	default:
		u, err := url.Parse(strings.TrimSpace(target))
		if err != nil || u.Host == "" {
			return kind
		}
		p := u.Path
		if len(p) > 18 {
			p = p[:14] + "…"
		}
		return u.Host + p
	}
}

// NormalizeKeywords cleans and deduplicates watchlist keywords.
func NormalizeKeywords(in []string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, k := range in {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" || len(k) > 64 || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
		if len(out) >= 30 {
			break
		}
	}
	return out
}

func (s *Store) scanNotifyRule(ctx context.Context, scan func(...any) error) (NotifyRule, error) {
	var r NotifyRule
	var en int
	var targetEnc, secEnc, kwJSON string
	if err := scan(&r.ID, &r.OwnerID, &r.Name, &r.Kind, &en, &targetEnc, &r.TargetHint, &secEnc,
		&r.ScopeType, &r.ScopeValue, &r.Trigger, &kwJSON, &r.SenderFilter,
		&r.SentCount, &r.LastSentAt, &r.LastError, &r.CreatedAt); err != nil {
		return r, err
	}
	r.Enabled = en != 0
	r.HasSecret = secEnc != ""
	if targetEnc != "" {
		if plain, err := s.DecryptSecret(ctx, targetEnc); err == nil {
			r.Target = plain
		}
	}
	if secEnc != "" {
		if plain, err := s.DecryptSecret(ctx, secEnc); err == nil {
			r.Secret = plain
		}
	}
	_ = json.Unmarshal([]byte(kwJSON), &r.Keywords)
	if r.Keywords == nil {
		r.Keywords = []string{}
	}
	return r, nil
}

const notifyCols = `id, owner_id, name, kind, enabled, target, target_hint, secret, scope_type, scope_value, trigger, keywords, sender_filter, sent_count, last_sent_at, last_error, created_at`

// NotifyRulesOf returns all notification rules belonging to ownerID.
func (s *Store) NotifyRulesOf(ctx context.Context, ownerID int64) ([]NotifyRule, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+notifyCols+` FROM notify_rules WHERE owner_id = ? ORDER BY id DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifyRule{}
	for rows.Next() {
		r, err := s.scanNotifyRule(ctx, rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActiveNotifyRulesOf returns only enabled notification rules belonging to ownerID.
func (s *Store) ActiveNotifyRulesOf(ctx context.Context, ownerID int64) ([]NotifyRule, error) {
	rows, err := s.conn().QueryContext(ctx, `SELECT `+notifyCols+` FROM notify_rules WHERE owner_id = ? AND enabled = 1 ORDER BY id`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NotifyRule{}
	for rows.Next() {
		r, err := s.scanNotifyRule(ctx, rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// NotifyRuleOf returns a single notification rule owned by ownerID.
func (s *Store) NotifyRuleOf(ctx context.Context, ownerID, id int64) (NotifyRule, error) {
	row := s.conn().QueryRowContext(ctx, `SELECT `+notifyCols+` FROM notify_rules WHERE id = ? AND owner_id = ?`, id, ownerID)
	r, err := s.scanNotifyRule(ctx, row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// SaveNotifyRule creates a new notification rule and encrypts its target/secret.
func (s *Store) SaveNotifyRule(ctx context.Context, r NotifyRule) (int64, error) {
	tEnc, err := s.EncryptSecret(ctx, r.Target)
	if err != nil {
		return 0, err
	}
	sEnc, err := s.EncryptSecret(ctx, r.Secret)
	if err != nil {
		return 0, err
	}
	kw, _ := json.Marshal(NormalizeKeywords(r.Keywords))
	hint := MaskNotifyTarget(r.Kind, r.Target)
	en := 0
	if r.Enabled {
		en = 1
	}
	res, err := s.conn().ExecContext(ctx, `INSERT INTO notify_rules
 (owner_id, name, kind, enabled, target, target_hint, secret, scope_type, scope_value, trigger, keywords, sender_filter, created_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.OwnerID, strings.TrimSpace(r.Name), r.Kind, en, tEnc, hint, sEnc,
		r.ScopeType, strings.TrimSpace(r.ScopeValue), r.Trigger, string(kw), strings.TrimSpace(r.SenderFilter), time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateNotifyRule updates an existing rule owned by ownerID. Empty Target or
// Secret preserves the existing encrypted value unless clearSecret is true.
func (s *Store) UpdateNotifyRule(ctx context.Context, r NotifyRule, clearSecret bool) error {
	cur, err := s.NotifyRuleOf(ctx, r.OwnerID, r.ID)
	if err != nil {
		return err
	}
	target := cur.Target
	if r.Target != "" {
		target = r.Target
	}
	secret := cur.Secret
	if clearSecret {
		secret = ""
	} else if r.Secret != "" {
		secret = r.Secret
	}
	tEnc, err := s.EncryptSecret(ctx, target)
	if err != nil {
		return err
	}
	sEnc, err := s.EncryptSecret(ctx, secret)
	if err != nil {
		return err
	}
	kw, _ := json.Marshal(NormalizeKeywords(r.Keywords))
	hint := MaskNotifyTarget(r.Kind, target)
	en := 0
	if r.Enabled {
		en = 1
	}
	_, err = s.conn().ExecContext(ctx, `UPDATE notify_rules
 SET name = ?, kind = ?, enabled = ?, target = ?, target_hint = ?, secret = ?,
     scope_type = ?, scope_value = ?, trigger = ?, keywords = ?, sender_filter = ?
 WHERE id = ? AND owner_id = ?`,
		strings.TrimSpace(r.Name), r.Kind, en, tEnc, hint, sEnc,
		r.ScopeType, strings.TrimSpace(r.ScopeValue), r.Trigger, string(kw), strings.TrimSpace(r.SenderFilter),
		r.ID, r.OwnerID)
	return err
}

// DeleteNotifyRule removes a rule owned by ownerID.
func (s *Store) DeleteNotifyRule(ctx context.Context, ownerID, id int64) bool {
	res, err := s.conn().ExecContext(ctx, `DELETE FROM notify_rules WHERE id = ? AND owner_id = ?`, id, ownerID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// RecordNotifyResult records the delivery status of a notification rule.
func (s *Store) RecordNotifyResult(ctx context.Context, id int64, errMsg string) {
	if errMsg == "" {
		_, _ = s.conn().ExecContext(ctx, `UPDATE notify_rules SET sent_count = sent_count + 1, last_sent_at = ?, last_error = '' WHERE id = ?`, time.Now().Unix(), id)
	} else {
		if len(errMsg) > 240 {
			errMsg = errMsg[:240]
		}
		_, _ = s.conn().ExecContext(ctx, `UPDATE notify_rules SET last_error = ? WHERE id = ?`, errMsg, id)
	}
}
