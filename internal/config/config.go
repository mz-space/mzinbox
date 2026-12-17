// Package config loads MZInbox runtime settings from environment variables so
// the same binary and container image run anywhere.
package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds the runtime settings loaded from the environment.
type Config struct {
	Brand       string        // MZINBOX_BRAND: name shown in the UI
	Domains     []string      // MZINBOX_DOMAINS: comma-separated domains we accept mail for
	SMTPAddr    string        // MZINBOX_SMTP_ADDR (":2525"; publish host :25 to it)
	HTTPAddr    string        // MZINBOX_HTTP_ADDR (":8080")
	DBPath      string        // MZINBOX_DB ("/data/mzinbox.db")
	TTL         time.Duration // MZINBOX_TTL: how long a message lives ("24h")
	MaxSize     int64         // MZINBOX_MAX_SIZE_MB: largest accepted message (10)
	PerInbox    int           // MZINBOX_PER_INBOX: messages kept per address (50)
	Hostname    string        // MZINBOX_HOSTNAME: SMTP greeting name (first domain)
	TrustProxy  bool          // MZINBOX_TRUST_PROXY: take client IP from CF-Connecting-IP / X-Real-IP / X-Forwarded-For
	NewPerHour  int           // MZINBOX_NEW_PER_HOUR: new addresses per IP per hour (30)
	ReadsPerMin int           // MZINBOX_READS_PER_MIN: API reads per IP per minute (120)
	SMTPPerMin  int           // MZINBOX_SMTP_PER_MIN: messages per sending IP per minute (60)
	TLSCert     string        // MZINBOX_TLS_CERT / MZINBOX_TLS_KEY: PEM files to offer STARTTLS (optional)
	TLSKey      string
	PublicURL   string // MZINBOX_PUBLIC_URL: https://mail.example.com (else taken from the request)
	PublicIP    string // MZINBOX_PUBLIC_IP: non-proxied public IP(s) for direct-MX DNS hints (comma-separated, optional)
	// AdminPassword (MZINBOX_ADMIN_PASSWORD) sets the /admin password at start.
	AdminPassword string
	// Microsoft OAuth2 credentials for Outlook mailboxes.
	MSClientID, MSClientSecret, MSTenant string // MZINBOX_MS_CLIENT_ID / _SECRET / _TENANT ("common")
	// MZPanelPollInterval is how often MZPanel mailboxes poll INBOX (default 60s).
	MZPanelPollInterval time.Duration // MZINBOX_MZPANEL_POLL ("60s")
}

// env reads MZINBOX_* and, for installs from before the rename, the same
// name with the legacy MZTEMP_ prefix.
func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	if rest, ok := strings.CutPrefix(k, "MZINBOX_"); ok {
		if v := strings.TrimSpace(os.Getenv("MZTEMP_" + rest)); v != "" {
			return v
		}
	}
	return def
}

// legacyDB keeps using the pre-rename database file (mztemp.db) while the
// new one does not exist beside it.
func legacyDB(path string) string {
	if filepath.Base(path) != "mzinbox.db" {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	old := filepath.Join(filepath.Dir(path), "mztemp.db")
	if _, err := os.Stat(old); err == nil {
		return old
	}
	return path
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil && n > 0 {
		return n
	}
	return def
}

// Load reads runtime configuration from environment variables.
func Load() Config {
	c := Config{
		Brand:       env("MZINBOX_BRAND", "MZInbox"),
		SMTPAddr:    env("MZINBOX_SMTP_ADDR", ":2525"),
		HTTPAddr:    env("MZINBOX_HTTP_ADDR", ":8080"),
		DBPath:      legacyDB(env("MZINBOX_DB", "/data/mzinbox.db")),
		MaxSize:     int64(envInt("MZINBOX_MAX_SIZE_MB", 10)) << 20,
		PerInbox:    envInt("MZINBOX_PER_INBOX", 50),
		TrustProxy:  env("MZINBOX_TRUST_PROXY", "1") == "1",
		NewPerHour:  envInt("MZINBOX_NEW_PER_HOUR", 30),
		ReadsPerMin: envInt("MZINBOX_READS_PER_MIN", 120),
		SMTPPerMin:  envInt("MZINBOX_SMTP_PER_MIN", 60),
		TLSCert:     env("MZINBOX_TLS_CERT", ""),
		TLSKey:      env("MZINBOX_TLS_KEY", ""),
		PublicURL:   env("MZINBOX_PUBLIC_URL", ""),
		PublicIP:    env("MZINBOX_PUBLIC_IP", ""),
	}
	c.AdminPassword = env("MZINBOX_ADMIN_PASSWORD", "")
	c.MSClientID, c.MSClientSecret, c.MSTenant = env("MZINBOX_MS_CLIENT_ID", ""), env("MZINBOX_MS_CLIENT_SECRET", ""), env("MZINBOX_MS_TENANT", "")
	c.TTL, _ = time.ParseDuration(env("MZINBOX_TTL", "24h"))
	if c.TTL < time.Minute {
		c.TTL = 24 * time.Hour
	}
	c.MZPanelPollInterval, _ = time.ParseDuration(env("MZINBOX_MZPANEL_POLL", "60s"))
	if c.MZPanelPollInterval < 10*time.Second {
		c.MZPanelPollInterval = 60 * time.Second
	}
	for _, d := range strings.Split(env("MZINBOX_DOMAINS", ""), ",") {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			c.Domains = append(c.Domains, d)
		}
	}
	c.Hostname = env("MZINBOX_HOSTNAME", "")
	if c.Hostname == "" && len(c.Domains) > 0 {
		c.Hostname = c.Domains[0]
	}
	if c.Hostname == "" {
		c.Hostname = "localhost"
	}
	return c
}
