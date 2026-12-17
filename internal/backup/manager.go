package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mzinbox/internal/store"
)

const (
	kvBackupConfig = "backup_config"
	kvBackupState  = "backup_state"
)

// Common operational errors returned by Manager.
var (
	ErrBusy             = errors.New("a backup or restore is already running")
	ErrNotConfigured    = errors.New("backup destination or passphrase is not configured")
	ErrConfirmRequired  = errors.New("type RESTORE to confirm")
	ErrChecksumMismatch = errors.New("backup checksum mismatch (file may be corrupted)")
)

// Hooks lets the host application pause/reload runtime services around an
// atomic live database swap.
type Hooks struct {
	BeforeSwap func()
	AfterSwap  func(ctx context.Context) error
}

// storedConfig is persisted in SQLite with SecretAccessKey and Passphrase
// encrypted via store.EncryptSecret.
type storedConfig struct {
	Provider        string `json:"provider"`
	AccountID       string `json:"account_id"`
	Region          string `json:"region"`
	Endpoint        string `json:"endpoint"`
	Bucket          string `json:"bucket"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"` // encrypted
	Prefix          string `json:"prefix"`
	PathStyle       bool   `json:"path_style"`
	Passphrase      string `json:"passphrase"` // encrypted
	Schedule        string `json:"schedule"`
	Hour            int    `json:"hour"`
	Weekday         int    `json:"weekday"`
	Keep            int    `json:"keep"`
}

// Manager coordinates encrypted S3 backups, retention pruning, live atomic
// restores, and the in-process backup scheduler.
type Manager struct {
	store      *store.Store
	host       string
	extraDirs  []string
	hooks      Hooks
	httpClient *http.Client
	now        func() time.Time
	workFactor int // 0 = age default (18); overridden only in tests

	mu       sync.Mutex
	version  string
	lastSlot string
	running  atomic.Bool
}

// NewManager creates a backup Manager backed by st.
func NewManager(st *store.Store, host string, hooks Hooks) *Manager {
	if host == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			host = h
		} else {
			host = "mzinbox"
		}
	}
	return &Manager{
		store:   st,
		host:    host,
		hooks:   hooks,
		now:     time.Now,
		version: "dev",
	}
}

// SetVersion updates the application version embedded in backup filenames and manifests.
func (m *Manager) SetVersion(v string) {
	if v == "" {
		return
	}
	m.mu.Lock()
	m.version = v
	m.mu.Unlock()
}

// Version returns the current application version string.
func (m *Manager) Version() string {
	m.mu.Lock()
	v := m.version
	m.mu.Unlock()
	return v
}

// SetExtraDirs configures optional on-disk blob/attachment directories outside
// SQLite to include in backups and restores.
func (m *Manager) SetExtraDirs(dirs []string) {
	m.mu.Lock()
	m.extraDirs = append([]string(nil), dirs...)
	m.mu.Unlock()
}

// IsRunning reports whether a backup or restore operation is currently active.
func (m *Manager) IsRunning() bool { return m.running.Load() }

// LoadConfig reads and decrypts the persisted backup configuration.
func (m *Manager) LoadConfig(ctx context.Context) (Config, error) {
	cfg := DefaultConfig()
	raw := m.store.KV(ctx, kvBackupConfig)
	if raw == "" {
		return cfg, nil
	}
	var sc storedConfig
	if err := json.Unmarshal([]byte(raw), &sc); err != nil {
		return cfg, fmt.Errorf("parse backup config: %w", err)
	}
	sec, err := m.store.DecryptSecret(ctx, sc.SecretAccessKey)
	if err != nil {
		return cfg, fmt.Errorf("decrypt S3 secret: %w", err)
	}
	pass, err := m.store.DecryptSecret(ctx, sc.Passphrase)
	if err != nil {
		return cfg, fmt.Errorf("decrypt backup passphrase: %w", err)
	}
	cfg = Config{
		Provider:        sc.Provider,
		AccountID:       sc.AccountID,
		Region:          sc.Region,
		Endpoint:        sc.Endpoint,
		Bucket:          sc.Bucket,
		AccessKeyID:     sc.AccessKeyID,
		SecretAccessKey: sec,
		Prefix:          sc.Prefix,
		PathStyle:       sc.PathStyle,
		Passphrase:      pass,
		Schedule:        sc.Schedule,
		Hour:            sc.Hour,
		Weekday:         sc.Weekday,
		Keep:            sc.Keep,
	}
	cfg.Normalize()
	return cfg, nil
}

// SaveConfig validates, encrypts secrets, and persists the backup configuration.
// Leaving SecretAccessKey or Passphrase blank preserves the previously saved value.
func (m *Manager) SaveConfig(ctx context.Context, in Config) (Config, error) {
	old, _ := m.LoadConfig(ctx)
	if in.SecretAccessKey == "" {
		in.SecretAccessKey = old.SecretAccessKey
	}
	if in.Passphrase == "" {
		in.Passphrase = old.Passphrase
	}
	in.Normalize()

	if in.Passphrase != "" && len(in.Passphrase) < MinPassphraseLen {
		return Config{}, fmt.Errorf("backup passphrase must be at least %d characters", MinPassphraseLen)
	}
	// If scheduling is turned on, require both destination and passphrase.
	if in.Schedule != ScheduleOff {
		if err := in.ValidateDestination(); err != nil {
			return Config{}, err
		}
		if len(in.Passphrase) < MinPassphraseLen {
			return Config{}, fmt.Errorf("set an encryption passphrase (%d+ characters) before enabling scheduled backups", MinPassphraseLen)
		}
	} else if in.Bucket != "" || in.AccessKeyID != "" || in.SecretAccessKey != "" || in.AccountID != "" || in.Endpoint != "" {
		// Validate partial destination inputs when user is configuring a destination.
		if err := in.ValidateDestination(); err != nil {
			return Config{}, err
		}
	}

	encSec, err := m.store.EncryptSecret(ctx, in.SecretAccessKey)
	if err != nil {
		return Config{}, fmt.Errorf("encrypt S3 secret: %w", err)
	}
	encPass, err := m.store.EncryptSecret(ctx, in.Passphrase)
	if err != nil {
		return Config{}, fmt.Errorf("encrypt backup passphrase: %w", err)
	}

	sc := storedConfig{
		Provider:        in.Provider,
		AccountID:       in.AccountID,
		Region:          in.Region,
		Endpoint:        in.Endpoint,
		Bucket:          in.Bucket,
		AccessKeyID:     in.AccessKeyID,
		SecretAccessKey: encSec,
		Prefix:          in.Prefix,
		PathStyle:       in.PathStyle,
		Passphrase:      encPass,
		Schedule:        in.Schedule,
		Hour:            in.Hour,
		Weekday:         in.Weekday,
		Keep:            in.Keep,
	}
	b, _ := json.Marshal(sc)
	if err := m.store.SetKV(ctx, kvBackupConfig, string(b)); err != nil {
		return Config{}, err
	}
	return in, nil
}

// LoadState returns the persisted last-run status.
func (m *Manager) LoadState(ctx context.Context) State {
	var st State
	if raw := m.store.KV(ctx, kvBackupState); raw != "" {
		_ = json.Unmarshal([]byte(raw), &st)
	}
	return st
}

func (m *Manager) saveState(ctx context.Context, st State) {
	b, _ := json.Marshal(st)
	_ = m.store.SetKV(ctx, kvBackupState, string(b))
}

// Status returns the browser-safe backup configuration, state, and next run time.
func (m *Manager) Status(ctx context.Context) (StatusView, error) {
	cfg, err := m.LoadConfig(ctx)
	if err != nil {
		return StatusView{}, err
	}
	now := m.now()
	next := cfg.NextRun(now)
	var nextUnix int64
	if !next.IsZero() {
		nextUnix = next.Unix()
	}
	tzName, offset := now.Zone()
	tzLabel := tzName
	if tzLabel == "" {
		tzLabel = fmt.Sprintf("UTC%+d", offset/3600)
	}
	return StatusView{
		Config:    cfg.View(),
		Ready:     cfg.Ready(),
		Running:   m.IsRunning(),
		State:     m.LoadState(ctx),
		NextRunAt: nextUnix,
		ServerTZ:  tzLabel,
	}, nil
}

// TestConnection tests put + get + delete against the S3 bucket using override
// (falling back to saved credentials for any blank secret fields) or saved config.
func (m *Manager) TestConnection(ctx context.Context, override *Config) error {
	saved, _ := m.LoadConfig(ctx)
	cfg := saved
	if override != nil && (override.Provider != "" || override.Bucket != "" || override.AccessKeyID != "" || override.SecretAccessKey != "" || override.Endpoint != "" || override.AccountID != "") {
		cfg = *override
		if cfg.SecretAccessKey == "" {
			cfg.SecretAccessKey = saved.SecretAccessKey
		}
		cfg.Normalize()
	}
	client, err := newS3Client(cfg, m.httpClient)
	if err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return client.TestConnection(tctx, cfg.Prefix)
}

func (m *Manager) activeExtraDirs() []string {
	m.mu.Lock()
	dirs := append([]string(nil), m.extraDirs...)
	m.mu.Unlock()

	if dbPath := m.store.Path(); dbPath != "" && dbPath != ":memory:" {
		baseDir := filepath.Dir(dbPath)
		for _, name := range []string{"attachments", "blobs"} {
			cand := filepath.Join(baseDir, name)
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				seen := false
				for _, existing := range dirs {
					if filepath.Clean(existing) == filepath.Clean(cand) {
						seen = true
						break
					}
				}
				if !seen {
					dirs = append(dirs, cand)
				}
			}
		}
	}
	return dirs
}

// RunBackup takes a consistent SQLite snapshot (plus any auxiliary directories),
// packs and encrypts it with age scrypt, uploads the archive and JSON manifest
// to S3, updates persisted run state, and prunes older backups beyond Keep.
func (m *Manager) RunBackup(ctx context.Context) (*BackupItem, error) {
	if !m.running.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	defer m.running.Store(false)

	cfg, err := m.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	if !cfg.Ready() {
		return nil, ErrNotConfigured
	}
	return m.runBackupLocked(ctx, cfg)
}

func (m *Manager) runBackupLocked(ctx context.Context, cfg Config) (*BackupItem, error) {
	started := m.now()
	fail := func(err error) (*BackupItem, error) {
		cleanMsg := redactSecrets(err.Error(), cfg.SecretAccessKey, cfg.Passphrase)
		m.saveState(context.WithoutCancel(ctx), State{
			LastRunAt:  started.Unix(),
			LastStatus: "error",
			LastError:  cleanMsg,
		})
		return nil, errors.New(cleanMsg)
	}

	client, err := newS3Client(cfg, m.httpClient)
	if err != nil {
		return fail(err)
	}

	tmpDir, err := os.MkdirTemp("", "mzinbox-backup-*")
	if err != nil {
		return fail(fmt.Errorf("create temp dir: %w", err))
	}
	defer os.RemoveAll(tmpDir)

	snapPath := filepath.Join(tmpDir, dbEntryName)
	if err := m.store.Snapshot(ctx, snapPath); err != nil {
		return fail(fmt.Errorf("snapshot database: %w", err))
	}

	ver := m.Version()
	key := ObjectKey(cfg.Prefix, m.host, ver, started)
	archivePath := filepath.Join(tmpDir, path.Base(key))

	size, sumHex, err := PackAndEncrypt(snapPath, m.activeExtraDirs(), archivePath, cfg.Passphrase, m.workFactor)
	if err != nil {
		return fail(err)
	}

	if err := client.PutFile(ctx, key, archivePath, "application/octet-stream"); err != nil {
		return fail(err)
	}

	manifest := Manifest{
		Key:       key,
		Size:      size,
		SHA256:    sumHex,
		Version:   ver,
		CreatedAt: started.UTC().Format(time.RFC3339),
		Host:      m.host,
		Format:    "tar.gz.age",
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")
	if err := client.PutBytes(ctx, ManifestKey(key), manifestBytes, "application/json"); err != nil {
		// Clean up the archive if its manifest could not be written.
		_ = client.Delete(context.WithoutCancel(ctx), key)
		return fail(err)
	}

	m.saveState(context.WithoutCancel(ctx), State{
		LastRunAt:  started.Unix(),
		LastStatus: "ok",
		LastSize:   size,
		LastKey:    key,
	})

	// Prune older objects with this prefix only.
	if pruned, perr := m.pruneWithClient(ctx, client, cfg); perr != nil {
		slog.Warn("backup retention prune failed", "err", perr)
	} else if pruned > 0 {
		slog.Info("backup pruned old objects", "count", pruned, "keep", cfg.Keep)
	}

	return &BackupItem{
		Key:         key,
		Name:        path.Base(key),
		Size:        size,
		SHA256:      sumHex,
		Version:     ver,
		CreatedAt:   started.UTC().Unix(),
		HasManifest: true,
	}, nil
}

// ListBackups lists managed backup archives under the configured prefix,
// enriching each entry from its companion JSON manifest when available.
func (m *Manager) ListBackups(ctx context.Context) (ListResult, error) {
	cfg, err := m.LoadConfig(ctx)
	if err != nil {
		return ListResult{}, err
	}
	if !cfg.DestinationReady() {
		return ListResult{Backups: []BackupItem{}, Configured: false}, nil
	}
	client, err := newS3Client(cfg, m.httpClient)
	if err != nil {
		return ListResult{}, err
	}
	items, total, err := listWithClient(ctx, client, cfg)
	if err != nil {
		return ListResult{}, err
	}
	return ListResult{
		Backups:    items,
		TotalSize:  total,
		Count:      len(items),
		Configured: true,
	}, nil
}

func listWithClient(ctx context.Context, client *s3Client, cfg Config) ([]BackupItem, int64, error) {
	pfx := BackupPrefix(cfg.Prefix)
	objs, err := client.List(ctx, pfx)
	if err != nil {
		return nil, 0, err
	}

	manifests := map[string]bool{}
	var archives []s3Object
	for _, o := range objs {
		if strings.HasSuffix(o.Key, ArchiveExtension+ManifestExtension) {
			manifests[o.Key] = true
			continue
		}
		if ValidateObjectKey(cfg.Prefix, o.Key) == nil {
			archives = append(archives, o)
		}
	}

	items := make([]BackupItem, len(archives))
	var totalSize int64
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for i, o := range archives {
		totalSize += o.Size
		ts, ver := ParseFilenameMeta(o.Key)
		if ts.IsZero() {
			ts = o.LastModified
		}
		item := BackupItem{
			Key:       o.Key,
			Name:      path.Base(o.Key),
			Size:      o.Size,
			Version:   ver,
			CreatedAt: ts.Unix(),
		}
		mKey := ManifestKey(o.Key)
		if manifests[mKey] {
			wg.Add(1)
			go func(idx int, base BackupItem, mk string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if raw, err := client.GetBytes(ctx, mk, 64<<10); err == nil {
					var mf Manifest
					if json.Unmarshal(raw, &mf) == nil {
						base.HasManifest = true
						if mf.SHA256 != "" {
							base.SHA256 = mf.SHA256
						}
						if mf.Version != "" {
							base.Version = mf.Version
						}
						if mf.Size > 0 {
							base.Size = mf.Size
						}
						if t, err := time.Parse(time.RFC3339, mf.CreatedAt); err == nil {
							base.CreatedAt = t.Unix()
						}
					}
				}
				items[idx] = base
			}(i, item, mKey)
		} else {
			items[i] = item
		}
	}
	wg.Wait()

	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].Key > items[j].Key
	})
	return items, totalSize, nil
}

func (m *Manager) pruneWithClient(ctx context.Context, client *s3Client, cfg Config) (int, error) {
	if cfg.Keep <= 0 {
		return 0, nil
	}
	items, _, err := listWithClient(ctx, client, cfg)
	if err != nil {
		return 0, err
	}
	if len(items) <= cfg.Keep {
		return 0, nil
	}
	var deleted int
	var firstErr error
	for _, old := range items[cfg.Keep:] {
		if err := client.Delete(ctx, old.Key); err != nil && firstErr == nil {
			firstErr = err
			continue
		}
		deleted++
		// Best-effort delete companion manifest (ignore not-found).
		_ = client.Delete(ctx, ManifestKey(old.Key))
	}
	return deleted, firstErr
}

// DownloadBackup opens a streaming reader for key in the configured bucket.
func (m *Manager) DownloadBackup(ctx context.Context, key string) (io.ReadCloser, int64, string, error) {
	cfg, err := m.LoadConfig(ctx)
	if err != nil {
		return nil, 0, "", err
	}
	if !cfg.DestinationReady() {
		return nil, 0, "", ErrNotConfigured
	}
	if err := ValidateObjectKey(cfg.Prefix, key); err != nil {
		return nil, 0, "", err
	}
	client, err := newS3Client(cfg, m.httpClient)
	if err != nil {
		return nil, 0, "", err
	}
	rc, size, err := client.GetStream(ctx, key)
	if err != nil {
		return nil, 0, "", err
	}
	return rc, size, path.Base(key), nil
}

// RestoreFromKey downloads key from S3, verifies its manifest SHA-256 (when
// present), decrypts and validates the SQLite database, snapshots current data,
// and atomically swaps in the restored data with automatic rollback on failure.
func (m *Manager) RestoreFromKey(ctx context.Context, key, passphrase, confirm string) error {
	if confirm != "RESTORE" {
		return ErrConfirmRequired
	}
	if passphrase == "" {
		return ErrWrongPassphrase
	}
	if !m.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer m.running.Store(false)

	cfg, err := m.LoadConfig(ctx)
	if err != nil {
		return err
	}
	if !cfg.DestinationReady() {
		return ErrNotConfigured
	}
	if err := ValidateObjectKey(cfg.Prefix, key); err != nil {
		return err
	}
	client, err := newS3Client(cfg, m.httpClient)
	if err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "mzinbox-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, "backup"+ArchiveExtension)
	if _, err := client.GetToFile(ctx, key, archivePath); err != nil {
		return err
	}

	// Verify SHA-256 against companion manifest if present.
	if raw, err := client.GetBytes(ctx, ManifestKey(key), 64<<10); err == nil {
		var mf Manifest
		if err := json.Unmarshal(raw, &mf); err == nil && mf.SHA256 != "" {
			gotSum, _, err := FileSHA256(archivePath)
			if err != nil {
				return fmt.Errorf("hash downloaded backup: %w", err)
			}
			if !strings.EqualFold(gotSum, mf.SHA256) {
				return ErrChecksumMismatch
			}
		}
	} else if !isS3NotFound(err) {
		// If manifest exists but could not be read due to network/auth error, fail safely.
		return fmt.Errorf("fetch backup manifest: %w", err)
	}

	return m.restoreFromArchiveFile(ctx, tmpDir, archivePath, passphrase)
}

// RestoreFromReader restores from an uploaded encrypted archive stream.
// If expectedSHA256 is non-empty, the stream digest must match it before
// decryption or any live data is touched.
func (m *Manager) RestoreFromReader(ctx context.Context, r io.Reader, passphrase, confirm, expectedSHA256 string) error {
	if confirm != "RESTORE" {
		return ErrConfirmRequired
	}
	if passphrase == "" {
		return ErrWrongPassphrase
	}
	if !m.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer m.running.Store(false)

	tmpDir, err := os.MkdirTemp("", "mzinbox-restore-up-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, "upload"+ArchiveExtension)
	out, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("read uploaded backup: %w", err)
	}
	if n == 0 {
		return errors.New("uploaded backup file is empty")
	}
	if expectedSHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), strings.TrimSpace(expectedSHA256)) {
		return ErrChecksumMismatch
	}

	return m.restoreFromArchiveFile(ctx, tmpDir, archivePath, passphrase)
}

func (m *Manager) restoreFromArchiveFile(ctx context.Context, tmpDir, archivePath, passphrase string) error {
	extractDir := filepath.Join(tmpDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o750); err != nil {
		return err
	}
	extractedDB, extraFilesDir, err := DecryptAndExtract(archivePath, extractDir, passphrase)
	if err != nil {
		return err
	}
	if err := store.ValidateFile(ctx, extractedDB); err != nil {
		return fmt.Errorf("backup validation failed: %w", err)
	}

	dbDir := filepath.Dir(m.store.Path())
	safetyDir, err := os.MkdirTemp(dbDir, ".mzinbox-safety-*")
	if err != nil {
		return fmt.Errorf("create safety snapshot dir: %w", err)
	}
	removeSafety := true
	defer func() {
		if removeSafety {
			_ = os.RemoveAll(safetyDir)
		}
	}()

	safetyDB := filepath.Join(safetyDir, dbEntryName)
	if err := m.store.Snapshot(ctx, safetyDB); err != nil {
		return fmt.Errorf("create safety snapshot: %w", err)
	}

	// Copy any existing extra directories into the safety snapshot as well.
	currentExtras := m.activeExtraDirs()
	safetyExtras := filepath.Join(safetyDir, "files")
	for _, d := range currentExtras {
		if err := copyDir(d, filepath.Join(safetyExtras, filepath.Base(d))); err != nil {
			return fmt.Errorf("snapshot extra dir %s: %w", filepath.Base(d), err)
		}
	}

	swapExtras := func() error {
		return restoreExtraDirs(dbDir, extraFilesDir, currentExtras)
	}
	rollbackExtras := func() {
		_ = restoreExtraDirs(dbDir, safetyExtras, currentExtras)
	}

	if m.hooks.BeforeSwap != nil {
		m.hooks.BeforeSwap()
	}

	if err := m.store.SwapDatabase(ctx, extractedDB, safetyDB, swapExtras, rollbackExtras); err != nil {
		// Store has rolled back to safetyDB; restart hooks on the original DB.
		if m.hooks.AfterSwap != nil {
			_ = m.hooks.AfterSwap(context.WithoutCancel(ctx))
		}
		return err
	}

	if m.hooks.AfterSwap != nil {
		if err := m.hooks.AfterSwap(ctx); err != nil {
			// Roll back if the application could not reload from the restored DB.
			slog.Error("post-restore reload failed; rolling back", "err", err)
			if rerr := m.store.SwapDatabase(context.WithoutCancel(ctx), safetyDB, safetyDB, func() error {
				rollbackExtras()
				return nil
			}, nil); rerr != nil {
				removeSafety = false
				return fmt.Errorf("reload failed (%w) and rollback failed (%v)", err, rerr)
			}
			_ = m.hooks.AfterSwap(context.WithoutCancel(ctx))
			return fmt.Errorf("reload restored database failed (rolled back): %w", err)
		}
	}

	return nil
}

// StartScheduler launches the in-process backup scheduler goroutine until ctx
// is canceled.
func (m *Manager) StartScheduler(ctx context.Context) {
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			if ran, err := m.MaybeRunScheduled(ctx); err != nil {
				slog.Error("scheduled backup failed", "err", err)
			} else if ran {
				slog.Info("scheduled backup completed")
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// MaybeRunScheduled evaluates the current schedule at m.now() and runs a backup
// if due, never overlapping an active run and firing at most once per scheduled
// hour slot.
func (m *Manager) MaybeRunScheduled(ctx context.Context) (bool, error) {
	cfg, err := m.LoadConfig(ctx)
	if err != nil || !cfg.Ready() || cfg.Schedule == ScheduleOff {
		return false, nil
	}
	now := m.now()
	if now.Hour() != cfg.Hour {
		return false, nil
	}
	if cfg.Schedule == ScheduleWeekly && int(now.Weekday()) != cfg.Weekday {
		return false, nil
	}

	slot := now.Format("2006-01-02-15")
	m.mu.Lock()
	if m.lastSlot == slot {
		m.mu.Unlock()
		return false, nil
	}
	m.mu.Unlock()

	// Avoid duplicate runs across process restarts within the same hour slot.
	st := m.LoadState(ctx)
	if st.LastRunAt > 0 && st.LastStatus == "ok" {
		prevSlot := time.Unix(st.LastRunAt, 0).In(now.Location()).Format("2006-01-02-15")
		if prevSlot == slot {
			m.mu.Lock()
			m.lastSlot = slot
			m.mu.Unlock()
			return false, nil
		}
	}

	if !m.running.CompareAndSwap(false, true) {
		return false, nil
	}
	defer m.running.Store(false)

	m.mu.Lock()
	m.lastSlot = slot
	m.mu.Unlock()

	_, err = m.runBackupLocked(ctx, cfg)
	return true, err
}

func copyDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

func restoreExtraDirs(dbDir, srcFilesRoot string, currentDirs []string) error {
	// Collect all target directory names (existing + incoming).
	targets := map[string]string{}
	for _, d := range currentDirs {
		targets[filepath.Base(d)] = d
	}
	if srcFilesRoot != "" {
		if entries, err := os.ReadDir(srcFilesRoot); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					if _, exists := targets[e.Name()]; !exists {
						targets[e.Name()] = filepath.Join(dbDir, e.Name())
					}
				}
			}
		}
	}
	for name, dstDir := range targets {
		if err := os.RemoveAll(dstDir); err != nil {
			return err
		}
		if srcFilesRoot != "" {
			srcDir := filepath.Join(srcFilesRoot, name)
			if info, err := os.Stat(srcDir); err == nil && info.IsDir() {
				if err := copyDir(srcDir, dstDir); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
