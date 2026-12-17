// Package backup implements scheduled and on-demand encrypted backups of
// MZInbox's SQLite database (and any auxiliary data directories) to
// S3-compatible object storage, along with verified atomic restoration.
package backup

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// Supported S3-compatible storage provider presets.
const (
	ProviderR2     = "r2"
	ProviderB2     = "b2"
	ProviderS3     = "s3"
	ProviderCustom = "custom"
)

// Supported automatic backup schedules.
const (
	ScheduleOff    = "off"
	ScheduleDaily  = "daily"
	ScheduleWeekly = "weekly"
)

const (
	DefaultKeep       = 14
	MinPassphraseLen  = 8
	ArchiveExtension  = ".tar.gz.age"
	ManifestExtension = ".json"
)

// Config holds the S3 destination, encryption passphrase, schedule, and
// retention policy. SecretAccessKey and Passphrase are encrypted at rest in
// SQLite and never returned to browsers.
type Config struct {
	Provider        string `json:"provider"`
	AccountID       string `json:"account_id"`
	Region          string `json:"region"`
	Endpoint        string `json:"endpoint"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	Prefix          string `json:"prefix"`
	PathStyle       bool   `json:"path_style"`
	Passphrase      string `json:"passphrase,omitempty"`
	Schedule        string `json:"schedule"`
	Hour            int    `json:"hour"`
	Weekday         int    `json:"weekday"` // 0=Sunday .. 6=Saturday
	Keep            int    `json:"keep"`
}

// ConfigView is the browser-safe representation of Config. Secrets are omitted;
// only presence booleans and the last 4 characters of the S3 secret are exposed.
type ConfigView struct {
	Provider         string `json:"provider"`
	AccountID        string `json:"account_id"`
	Region           string `json:"region"`
	Endpoint         string `json:"endpoint"`
	ResolvedEndpoint string `json:"resolved_endpoint"`
	Bucket           string `json:"bucket"`
	AccessKeyID      string `json:"access_key_id"`
	HasSecret        bool   `json:"has_secret"`
	SecretLast4      string `json:"secret_last4"`
	Prefix           string `json:"prefix"`
	PathStyle        bool   `json:"path_style"`
	HasPassphrase    bool   `json:"has_passphrase"`
	Schedule         string `json:"schedule"`
	Hour             int    `json:"hour"`
	Weekday          int    `json:"weekday"`
	Keep             int    `json:"keep"`
}

// State records the outcome of the most recent backup attempt.
type State struct {
	LastRunAt  int64  `json:"last_run_at"`
	LastStatus string `json:"last_status"` // "" | "ok" | "error"
	LastSize   int64  `json:"last_size"`
	LastError  string `json:"last_error"`
	LastKey    string `json:"last_key"`
}

// Manifest is stored alongside each encrypted backup archive as <key>.json.
type Manifest struct {
	Key       string `json:"key"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Version   string `json:"version"`
	CreatedAt string `json:"created_at"` // RFC3339 UTC
	Host      string `json:"host"`
	Format    string `json:"format"`
}

// BackupItem describes one backup stored in the S3 bucket.
type BackupItem struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Version     string `json:"version"`
	CreatedAt   int64  `json:"created_at"` // unix seconds
	HasManifest bool   `json:"has_manifest"`
}

// ListResult summarizes all managed backups under the configured prefix.
type ListResult struct {
	Backups    []BackupItem `json:"backups"`
	TotalSize  int64        `json:"total_size"`
	Count      int          `json:"count"`
	Configured bool         `json:"configured"`
}

// StatusView bundles redacted config, execution state, and schedule metadata.
type StatusView struct {
	Config    ConfigView `json:"config"`
	Ready     bool       `json:"ready"`
	Running   bool       `json:"running"`
	State     State      `json:"state"`
	NextRunAt int64      `json:"next_run_at"`
	ServerTZ  string     `json:"server_tz"`
}

// DefaultConfig returns the default backup configuration (Cloudflare R2 preset,
// schedule off, retention 14).
func DefaultConfig() Config {
	return Config{
		Provider:  ProviderR2,
		Region:    "auto",
		PathStyle: true,
		Schedule:  ScheduleOff,
		Hour:      3,
		Weekday:   0,
		Keep:      DefaultKeep,
	}
}

// Normalize trims fields and clamps values into valid ranges.
func (c *Config) Normalize() {
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	switch c.Provider {
	case ProviderR2, ProviderB2, ProviderS3, ProviderCustom:
	default:
		c.Provider = ProviderR2
	}
	c.AccountID = strings.TrimSpace(c.AccountID)
	c.Region = strings.TrimSpace(c.Region)
	c.Endpoint = strings.TrimRight(strings.TrimSpace(c.Endpoint), "/")
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.AccessKeyID = strings.TrimSpace(c.AccessKeyID)
	c.Prefix = CleanPrefix(c.Prefix)

	if c.Provider == ProviderR2 {
		c.Region = "auto"
		c.PathStyle = true
	} else if c.Provider == ProviderB2 {
		c.PathStyle = true
	}

	c.Schedule = strings.ToLower(strings.TrimSpace(c.Schedule))
	switch c.Schedule {
	case ScheduleOff, ScheduleDaily, ScheduleWeekly:
	default:
		c.Schedule = ScheduleOff
	}
	if c.Hour < 0 || c.Hour > 23 {
		c.Hour = 3
	}
	if c.Weekday < 0 || c.Weekday > 6 {
		c.Weekday = 0
	}
	if c.Keep <= 0 {
		c.Keep = DefaultKeep
	}
	if c.Keep > 3650 {
		c.Keep = 3650
	}
}

// CleanPrefix normalizes an optional S3 object key prefix (no leading or trailing slash).
func CleanPrefix(p string) string {
	p = strings.TrimSpace(p)
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.Trim(p, "/")
	if p == "" || p == "." {
		return ""
	}
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/")
}

var r2AccountRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{4,64}$`)
var regionRe = regexp.MustCompile(`^[a-z0-9-]{2,40}$`)

// ResolvedEndpoint returns the effective S3 endpoint URL for the configured
// provider preset. Returns "" for standard AWS S3 (which uses the SDK's
// regional endpoint resolver).
func (c Config) ResolvedEndpoint() string {
	switch c.Provider {
	case ProviderR2:
		if c.Endpoint != "" {
			return c.Endpoint
		}
		if c.AccountID != "" {
			return "https://" + c.AccountID + ".r2.cloudflarestorage.com"
		}
		return ""
	case ProviderB2:
		if c.Endpoint != "" {
			return c.Endpoint
		}
		if c.Region != "" {
			return "https://s3." + c.Region + ".backblazeb2.com"
		}
		return ""
	case ProviderS3:
		return c.Endpoint
	case ProviderCustom:
		return c.Endpoint
	}
	return c.Endpoint
}

// ResolvedRegion returns the signing region to pass to the S3 client.
func (c Config) ResolvedRegion() string {
	switch c.Provider {
	case ProviderR2:
		return "auto"
	case ProviderB2:
		if c.Region != "" {
			return c.Region
		}
		if u, err := url.Parse(c.Endpoint); err == nil {
			host := strings.ToLower(u.Hostname())
			if rest, ok := strings.CutPrefix(host, "s3."); ok {
				if reg, ok := strings.CutSuffix(rest, ".backblazeb2.com"); ok && reg != "" {
					return reg
				}
			}
		}
		return "us-west-004"
	case ProviderS3:
		if c.Region != "" {
			return c.Region
		}
		return "us-east-1"
	default:
		if c.Region != "" {
			return c.Region
		}
		return "us-east-1"
	}
}

// UsePathStyle reports whether path-style S3 addressing should be enabled.
func (c Config) UsePathStyle() bool {
	switch c.Provider {
	case ProviderR2, ProviderB2:
		return true
	case ProviderS3:
		if c.Endpoint != "" || c.PathStyle || strings.Contains(c.Bucket, ".") {
			return true
		}
		return false
	default:
		return c.PathStyle
	}
}

// ValidateDestination checks that all required S3 connection fields are present
// and well-formed.
func (c Config) ValidateDestination() error {
	switch c.Provider {
	case ProviderR2:
		if c.Endpoint == "" {
			if c.AccountID == "" {
				return errors.New("enter your Cloudflare Account ID")
			}
			if !r2AccountRe.MatchString(c.AccountID) {
				return errors.New("invalid Cloudflare Account ID")
			}
		}
	case ProviderB2:
		if c.Endpoint == "" && c.Region == "" {
			return errors.New("enter the Backblaze B2 region (e.g. us-west-004) or endpoint")
		}
		if c.Region != "" && !regionRe.MatchString(strings.ToLower(c.Region)) {
			return errors.New("invalid Backblaze B2 region")
		}
	case ProviderS3:
		if c.Region == "" {
			return errors.New("enter the AWS region (e.g. us-east-1)")
		}
		if !regionRe.MatchString(strings.ToLower(c.Region)) {
			return errors.New("invalid AWS region")
		}
	case ProviderCustom:
		if c.Endpoint == "" {
			return errors.New("enter the S3 endpoint URL")
		}
	default:
		return errors.New("unsupported storage provider")
	}
	if ep := c.ResolvedEndpoint(); ep != "" {
		u, err := url.Parse(ep)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("endpoint must be a valid http:// or https:// URL")
		}
	}
	if c.Bucket == "" {
		return errors.New("enter a bucket name")
	}
	if strings.ContainsAny(c.Bucket, "/\\ \t\r\n") {
		return errors.New("invalid bucket name")
	}
	if c.AccessKeyID == "" {
		return errors.New("enter the Access Key ID")
	}
	if c.SecretAccessKey == "" {
		return errors.New("enter the Secret Access Key")
	}
	return nil
}

// DestinationReady reports whether S3 destination settings are complete.
func (c Config) DestinationReady() bool {
	return c.ValidateDestination() == nil
}

// Ready reports whether both the S3 destination and encryption passphrase are set.
func (c Config) Ready() bool {
	return c.DestinationReady() && len(c.Passphrase) >= MinPassphraseLen
}

// View returns a redacted ConfigView safe to send to browsers.
func (c Config) View() ConfigView {
	last4 := ""
	if len(c.SecretAccessKey) >= 4 {
		last4 = c.SecretAccessKey[len(c.SecretAccessKey)-4:]
	}
	return ConfigView{
		Provider:         c.Provider,
		AccountID:        c.AccountID,
		Region:           c.Region,
		Endpoint:         c.Endpoint,
		ResolvedEndpoint: c.ResolvedEndpoint(),
		Bucket:           c.Bucket,
		AccessKeyID:      c.AccessKeyID,
		HasSecret:        c.SecretAccessKey != "",
		SecretLast4:      last4,
		Prefix:           c.Prefix,
		PathStyle:        c.UsePathStyle(),
		HasPassphrase:    c.Passphrase != "",
		Schedule:         c.Schedule,
		Hour:             c.Hour,
		Weekday:          c.Weekday,
		Keep:             c.Keep,
	}
}

// NextRun computes the next scheduled backup time strictly after now in now's
// location (server local time). Returns zero time when scheduling is disabled
// or backups are not ready.
func (c Config) NextRun(now time.Time) time.Time {
	if !c.Ready() || c.Schedule == ScheduleOff || c.Schedule == "" {
		return time.Time{}
	}
	loc := now.Location()
	y, m, d := now.Date()
	switch c.Schedule {
	case ScheduleDaily:
		cand := time.Date(y, m, d, c.Hour, 0, 0, 0, loc)
		if !cand.After(now) {
			cand = time.Date(y, m, d+1, c.Hour, 0, 0, 0, loc)
		}
		return cand
	case ScheduleWeekly:
		daysUntil := (c.Weekday - int(now.Weekday()) + 7) % 7
		cand := time.Date(y, m, d+daysUntil, c.Hour, 0, 0, 0, loc)
		if !cand.After(now) {
			cand = time.Date(y, m, d+daysUntil+7, c.Hour, 0, 0, 0, loc)
		}
		return cand
	default:
		return time.Time{}
	}
}

var hostSanitizeRe = regexp.MustCompile(`[^a-z0-9.-]+`)

// SanitizeHost converts a hostname into a safe filename token.
func SanitizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = hostSanitizeRe.ReplaceAllString(h, "-")
	h = strings.Trim(h, "-.")
	if h == "" {
		return "mzinbox"
	}
	if len(h) > 48 {
		h = strings.TrimRight(h[:48], "-.")
	}
	return h
}

// ObjectKey builds the canonical S3 key for a backup archive:
// <prefix>/mzinbox-<host>-<UTC timestamp>-v<version>.tar.gz.age
func ObjectKey(prefix, host, version string, at time.Time) string {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if ver == "" {
		ver = "dev"
	}
	ver = hostSanitizeRe.ReplaceAllString(strings.ToLower(ver), "-")
	name := fmt.Sprintf("mzinbox-%s-%s-v%s%s", SanitizeHost(host), at.UTC().Format("20060102T150405Z"), ver, ArchiveExtension)
	prefix = CleanPrefix(prefix)
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

// ManifestKey returns the companion JSON manifest key for a backup archive key.
func ManifestKey(objectKey string) string {
	return objectKey + ManifestExtension
}

// BackupPrefix returns the key prefix that all managed backup objects start with.
func BackupPrefix(prefix string) string {
	prefix = CleanPrefix(prefix)
	if prefix == "" {
		return "mzinbox-"
	}
	return prefix + "/mzinbox-"
}

// ValidateObjectKey ensures key is a managed backup archive directly under prefix.
func ValidateObjectKey(prefix, key string) error {
	if key == "" || strings.Contains(key, "..") || strings.HasPrefix(key, "/") {
		return errors.New("invalid backup key")
	}
	wantPrefix := BackupPrefix(prefix)
	if !strings.HasPrefix(key, wantPrefix) {
		return errors.New("backup key is outside the configured prefix")
	}
	if !strings.HasSuffix(key, ArchiveExtension) {
		return errors.New("backup key is not an encrypted archive")
	}
	rest := strings.TrimPrefix(key, wantPrefix)
	if strings.Contains(rest, "/") || rest == "" {
		return errors.New("invalid backup filename")
	}
	return nil
}

var filenameMetaRe = regexp.MustCompile(`^mzinbox-.+-(\d{8}T\d{6}Z)-v([^/]+)\.tar\.gz\.age$`)

// ParseFilenameMeta extracts timestamp and version from a backup filename when
// its companion manifest is missing.
func ParseFilenameMeta(key string) (createdAt time.Time, version string) {
	base := path.Base(key)
	m := filenameMetaRe.FindStringSubmatch(base)
	if len(m) == 3 {
		if t, err := time.Parse("20060102T150405Z", m[1]); err == nil {
			createdAt = t
		}
		version = m[2]
	}
	return
}

// redactSecrets removes any occurrences of secret strings from s.
func redactSecrets(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec != "" && len(sec) >= 4 {
			s = strings.ReplaceAll(s, sec, "[REDACTED]")
		}
	}
	return s
}
