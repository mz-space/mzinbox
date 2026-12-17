package backup

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mzinbox/internal/store"
)

// fakeS3 is a minimal in-memory S3-compatible server (path-style) over httptest.
type fakeS3 struct {
	srv *httptest.Server

	mu      sync.Mutex
	objects map[string]*fakeObj
	putHook func(key string)
}

type fakeObj struct {
	data    []byte
	modTime time.Time
	etag    string
}

func newFakeS3(t *testing.T) *fakeS3 {
	t.Helper()
	f := &fakeS3{objects: map[string]*fakeObj{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeS3) handle(w http.ResponseWriter, r *http.Request) {
	// Path-style URL: /<bucket> or /<bucket>/<key>
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, hasKey := strings.Cut(trimmed, "/")
	if bucket == "" {
		http.Error(w, "missing bucket", http.StatusBadRequest)
		return
	}
	full := func(k string) string { return bucket + "/" + k }

	switch r.Method {
	case http.MethodGet:
		if !hasKey || key == "" {
			// ListObjectsV2
			prefix := r.URL.Query().Get("prefix")
			type contents struct {
				Key          string `xml:"Key"`
				LastModified string `xml:"LastModified"`
				ETag         string `xml:"ETag"`
				Size         int64  `xml:"Size"`
			}
			type listResp struct {
				XMLName     xml.Name   `xml:"ListBucketResult"`
				Name        string     `xml:"Name"`
				Prefix      string     `xml:"Prefix"`
				KeyCount    int        `xml:"KeyCount"`
				IsTruncated bool       `xml:"IsTruncated"`
				Contents    []contents `xml:"Contents"`
			}
			f.mu.Lock()
			var items []contents
			for k, o := range f.objects {
				bkt, objKey, _ := strings.Cut(k, "/")
				if bkt != bucket || !strings.HasPrefix(objKey, prefix) {
					continue
				}
				items = append(items, contents{
					Key:          objKey,
					LastModified: o.modTime.UTC().Format(time.RFC3339),
					ETag:         `"` + o.etag + `"`,
					Size:         int64(len(o.data)),
				})
			}
			f.mu.Unlock()
			sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(listResp{
				Name: bucket, Prefix: prefix, KeyCount: len(items), IsTruncated: false, Contents: items,
			})
			return
		}
		f.mu.Lock()
		o, ok := f.objects[full(key)]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>Not found</Message></Error>`))
			return
		}
		w.Header().Set("ETag", `"`+o.etag+`"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(o.data)

	case http.MethodPut:
		f.mu.Lock()
		hook := f.putHook
		f.mu.Unlock()
		if hook != nil {
			hook(key)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sum := md5.Sum(data)
		etag := hex.EncodeToString(sum[:])
		f.mu.Lock()
		f.objects[full(key)] = &fakeObj{data: data, modTime: time.Now().UTC(), etag: etag}
		f.mu.Unlock()
		w.Header().Set("ETag", `"`+etag+`"`)
		w.WriteHeader(http.StatusOK)

	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, full(key))
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (f *fakeS3) keys(bucket string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		if rest, ok := strings.CutPrefix(k, bucket+"/"); ok {
			out = append(out, rest)
		}
	}
	sort.Strings(out)
	return out
}

func (f *fakeS3) putRaw(bucket, key string, data []byte) {
	sum := md5.Sum(data)
	f.mu.Lock()
	f.objects[bucket+"/"+key] = &fakeObj{data: data, modTime: time.Now().UTC(), etag: hex.EncodeToString(sum[:])}
	f.mu.Unlock()
}

func testManager(t *testing.T, s3srv *fakeS3, prefix string) (*Manager, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mzinbox.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	m := NewManager(st, "mail.example.test", Hooks{})
	m.SetVersion("0.21.0")
	m.workFactor = 10 // fast scrypt for unit tests

	cfg := Config{
		Provider:        ProviderCustom,
		Endpoint:        s3srv.srv.URL,
		Region:          "us-east-1",
		Bucket:          "test-bucket",
		AccessKeyID:     "AKIA_TEST_KEY",
		SecretAccessKey: "super-secret-key-9876",
		Prefix:          prefix,
		PathStyle:       true,
		Passphrase:      "correct-horse-battery-staple",
		Schedule:        ScheduleOff,
		Hour:            3,
		Keep:            14,
	}
	if _, err := m.SaveConfig(t.Context(), cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	return m, st, dir
}

func TestProviderPresetsAndConfigRedaction(t *testing.T) {
	r2 := Config{Provider: ProviderR2, AccountID: "abcd1234efgh5678", Bucket: "b", AccessKeyID: "ak", SecretAccessKey: "my-secret-4321", Passphrase: "long-passphrase"}
	r2.Normalize()
	if got := r2.ResolvedEndpoint(); got != "https://abcd1234efgh5678.r2.cloudflarestorage.com" {
		t.Fatalf("R2 endpoint = %q", got)
	}
	if r2.ResolvedRegion() != "auto" || !r2.UsePathStyle() {
		t.Fatalf("R2 region=%q pathStyle=%v", r2.ResolvedRegion(), r2.UsePathStyle())
	}
	v := r2.View()
	if !v.HasSecret || v.SecretLast4 != "4321" || !v.HasPassphrase {
		t.Fatalf("unexpected view: %+v", v)
	}

	b2 := Config{Provider: ProviderB2, Region: "us-west-004", Bucket: "b", AccessKeyID: "ak", SecretAccessKey: "sec"}
	b2.Normalize()
	if got := b2.ResolvedEndpoint(); got != "https://s3.us-west-004.backblazeb2.com" {
		t.Fatalf("B2 endpoint = %q", got)
	}

	awsS3 := Config{Provider: ProviderS3, Region: "eu-central-1", Bucket: "clean-bucket", AccessKeyID: "ak", SecretAccessKey: "sec"}
	awsS3.Normalize()
	if awsS3.ResolvedEndpoint() != "" || awsS3.UsePathStyle() {
		t.Fatalf("AWS S3 endpoint=%q pathStyle=%v", awsS3.ResolvedEndpoint(), awsS3.UsePathStyle())
	}
	awsDot := awsS3
	awsDot.Bucket = "my.dotted.bucket"
	if !awsDot.UsePathStyle() {
		t.Fatalf("expected path style for dotted S3 bucket")
	}

	// Secrets stored in SQLite must be encrypted, never plaintext.
	s3srv := newFakeS3(t)
	_, st, _ := testManager(t, s3srv, "mzinbox")
	raw := st.KV(t.Context(), kvBackupConfig)
	if strings.Contains(raw, "super-secret-key-9876") || strings.Contains(raw, "correct-horse-battery-staple") {
		t.Fatalf("plaintext secret leaked into SQLite settings: %s", raw)
	}
}

func TestConnectionProbe(t *testing.T) {
	s3srv := newFakeS3(t)
	m, _, _ := testManager(t, s3srv, "probes")

	if err := m.TestConnection(t.Context(), nil); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}
	if keys := s3srv.keys("test-bucket"); len(keys) != 0 {
		t.Fatalf("probe object was not deleted: %v", keys)
	}
}

func TestBackupListRestoreRoundTrip(t *testing.T) {
	s3srv := newFakeS3(t)
	m, st, dir := testManager(t, s3srv, "prod/mzinbox")

	var beforeCalled, afterCalled int
	m.hooks = Hooks{
		BeforeSwap: func() { beforeCalled++ },
		AfterSwap:  func(context.Context) error { afterCalled++; return nil },
	}

	ctx := t.Context()
	// Populate DB + an auxiliary blobs directory to verify both are backed up and restored.
	if _, err := st.InsertDomain(ctx, "example.test", true, true); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	if _, err := st.Save(ctx, "alice@example.test", &store.Message{
		Summary: store.Summary{From: "bob@sender.test", Subject: "Original Subject", Snippet: "hello", Code: "123456"},
		To:      "alice@example.test",
		Raw:     []byte("From: bob@sender.test\r\nSubject: Original Subject\r\n\r\nCode 123456"),
	}, 50); err != nil {
		t.Fatalf("save message: %v", err)
	}
	blobDir := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobDir, "note.txt"), []byte("original-blob"), 0o600); err != nil {
		t.Fatal(err)
	}

	item, err := m.RunBackup(ctx)
	if err != nil {
		t.Fatalf("RunBackup: %v", err)
	}
	if !strings.HasPrefix(item.Key, "prod/mzinbox/mzinbox-mail.example.test-") || !strings.HasSuffix(item.Key, "-v0.21.0.tar.gz.age") {
		t.Fatalf("unexpected object key: %q", item.Key)
	}
	if item.Size <= 0 || len(item.SHA256) != 64 {
		t.Fatalf("unexpected backup metadata: %+v", item)
	}

	// List backups and check total size & manifest data.
	listed, err := m.ListBackups(ctx)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if listed.Count != 1 || listed.TotalSize != item.Size || !listed.Backups[0].HasManifest || listed.Backups[0].Version != "0.21.0" {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	// Download backup archive to verify streaming download works.
	rc, dlSize, dlName, err := m.DownloadBackup(ctx, item.Key)
	if err != nil {
		t.Fatalf("DownloadBackup: %v", err)
	}
	dlBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if int64(len(dlBytes)) != item.Size || dlSize != item.Size || dlName != item.Name {
		t.Fatalf("download mismatch: len=%d size=%d name=%q", len(dlBytes), dlSize, dlName)
	}

	// Mutate live DB and blob dir after backup.
	if _, err := st.Save(ctx, "mutated@example.test", &store.Message{
		Summary: store.Summary{From: "x@y.test", Subject: "After Backup"},
		Raw:     []byte("Subject: After Backup\r\n\r\nmutated"),
	}, 50); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(blobDir, "note.txt"), []byte("mutated-blob"), 0o600)

	// Confirm guard must be enforced.
	if err := m.RestoreFromKey(ctx, item.Key, "correct-horse-battery-staple", "NOPE"); !errors.Is(err, ErrConfirmRequired) {
		t.Fatalf("expected ErrConfirmRequired, got %v", err)
	}

	// Restore from S3 key.
	if err := m.RestoreFromKey(ctx, item.Key, "correct-horse-battery-staple", "RESTORE"); err != nil {
		t.Fatalf("RestoreFromKey: %v", err)
	}
	if beforeCalled != 1 || afterCalled != 1 {
		t.Fatalf("hooks not called: before=%d after=%d", beforeCalled, afterCalled)
	}

	// Verify original message is back and post-backup mutation is gone.
	aliceMsgs, err := st.Inbox(ctx, "alice@example.test")
	if err != nil || len(aliceMsgs) != 1 || aliceMsgs[0].Subject != "Original Subject" {
		t.Fatalf("restored alice inbox = %+v, err=%v", aliceMsgs, err)
	}
	mutMsgs, err := st.Inbox(ctx, "mutated@example.test")
	if err != nil || len(mutMsgs) != 0 {
		t.Fatalf("expected mutated inbox empty after restore, got %+v (err=%v)", mutMsgs, err)
	}
	gotBlob, err := os.ReadFile(filepath.Join(blobDir, "note.txt"))
	if err != nil || string(gotBlob) != "original-blob" {
		t.Fatalf("restored blob = %q, err=%v", string(gotBlob), err)
	}

	// Also test RestoreFromReader (uploaded archive) round-trip.
	if _, err := st.Save(ctx, "temp@example.test", &store.Message{
		Summary: store.Summary{Subject: "Temporary"},
		Raw:     []byte("Subject: Temporary\r\n\r\nhi"),
	}, 50); err != nil {
		t.Fatal(err)
	}
	if err := m.RestoreFromReader(ctx, bytes.NewReader(dlBytes), "correct-horse-battery-staple", "RESTORE", item.SHA256); err != nil {
		t.Fatalf("RestoreFromReader: %v", err)
	}
	if tmpMsgs, _ := st.Inbox(ctx, "temp@example.test"); len(tmpMsgs) != 0 {
		t.Fatalf("expected temp inbox gone after uploaded restore, got %+v", tmpMsgs)
	}
}

func TestRestoreWrongPassphrase(t *testing.T) {
	s3srv := newFakeS3(t)
	m, st, _ := testManager(t, s3srv, "wp")
	ctx := t.Context()

	_, _ = st.Save(ctx, "keep@example.test", &store.Message{
		Summary: store.Summary{Subject: "Must Survive"},
		Raw:     []byte("Subject: Must Survive\r\n\r\nbody"),
	}, 50)

	item, err := m.RunBackup(ctx)
	if err != nil {
		t.Fatalf("RunBackup: %v", err)
	}

	// Add a newer message that must remain untouched when restore fails.
	_, _ = st.Save(ctx, "live@example.test", &store.Message{
		Summary: store.Summary{Subject: "Live Data"},
		Raw:     []byte("Subject: Live Data\r\n\r\nbody"),
	}, 50)

	err = m.RestoreFromKey(ctx, item.Key, "completely-wrong-passphrase", "RESTORE")
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("expected ErrWrongPassphrase, got %v", err)
	}

	msgs, err := st.Inbox(ctx, "live@example.test")
	if err != nil || len(msgs) != 1 {
		t.Fatalf("live DB was damaged after wrong-passphrase restore: %+v, err=%v", msgs, err)
	}
}

func TestRestoreChecksumMismatchAndRollback(t *testing.T) {
	s3srv := newFakeS3(t)
	m, st, _ := testManager(t, s3srv, "chk")
	ctx := t.Context()

	_, _ = st.Save(ctx, "v1@example.test", &store.Message{
		Summary: store.Summary{Subject: "Version 1"},
		Raw:     []byte("Subject: Version 1\r\n\r\nv1"),
	}, 50)
	item, err := m.RunBackup(ctx)
	if err != nil {
		t.Fatalf("RunBackup: %v", err)
	}

	// Write newer live data.
	_, _ = st.Save(ctx, "v2@example.test", &store.Message{
		Summary: store.Summary{Subject: "Version 2 Live"},
		Raw:     []byte("Subject: Version 2 Live\r\n\r\nv2"),
	}, 50)

	// 1. Corrupt the stored archive in S3 -> must fail with ErrChecksumMismatch and keep v2 intact.
	s3srv.mu.Lock()
	orig := append([]byte(nil), s3srv.objects["test-bucket/"+item.Key].data...)
	corrupted := append([]byte(nil), orig...)
	corrupted[len(corrupted)-1] ^= 0xff
	s3srv.objects["test-bucket/"+item.Key].data = corrupted
	s3srv.mu.Unlock()

	err = m.RestoreFromKey(ctx, item.Key, "correct-horse-battery-staple", "RESTORE")
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	if msgs, err := st.Inbox(ctx, "v2@example.test"); err != nil || len(msgs) != 1 {
		t.Fatalf("expected v2 intact after checksum mismatch, got %+v (err=%v)", msgs, err)
	}

	// 2. Restore original bytes, then force AfterSwap hook to fail -> verify atomic rollback to safety snapshot!
	s3srv.putRaw("test-bucket", item.Key, orig)
	failOnce := true
	m.hooks = Hooks{
		AfterSwap: func(context.Context) error {
			if failOnce {
				failOnce = false
				return errors.New("simulated reload failure")
			}
			return nil
		},
	}
	err = m.RestoreFromKey(ctx, item.Key, "correct-horse-battery-staple", "RESTORE")
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	// v2 must still be present because rollback restored the safety snapshot!
	if msgs, err := st.Inbox(ctx, "v2@example.test"); err != nil || len(msgs) != 1 {
		t.Fatalf("rollback failed to preserve v2 live data: %+v (err=%v)", msgs, err)
	}
}

func TestRetentionPruningPrefixIsolation(t *testing.T) {
	s3srv := newFakeS3(t)
	m, _, _ := testManager(t, s3srv, "app-a")
	ctx := t.Context()

	// Seed unrelated objects in the same bucket (and under a sibling prefix) that MUST NOT be deleted.
	s3srv.putRaw("test-bucket", "app-a/unrelated.txt", []byte("keep me"))
	s3srv.putRaw("test-bucket", "other-prefix/mzinbox-mail-20260101T000000Z-v0.21.0.tar.gz.age", []byte("keep other"))

	cfg, _ := m.LoadConfig(ctx)
	cfg.Keep = 3
	if _, err := m.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	baseTime := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var created []string
	for i := 0; i < 5; i++ {
		ts := baseTime.Add(time.Duration(i) * time.Hour)
		m.now = func() time.Time { return ts }
		item, err := m.RunBackup(ctx)
		if err != nil {
			t.Fatalf("RunBackup #%d: %v", i, err)
		}
		created = append(created, item.Key)
	}

	listed, err := m.ListBackups(ctx)
	if err != nil {
		t.Fatalf("ListBackups: %v", err)
	}
	if listed.Count != 3 {
		t.Fatalf("expected 3 retained backups, got %d (%+v)", listed.Count, listed.Backups)
	}
	// Newest 3 (indices 4, 3, 2) must remain; oldest 2 (indices 0, 1) and their manifests must be gone.
	keys := s3srv.keys("test-bucket")
	keySet := map[string]bool{}
	for _, k := range keys {
		keySet[k] = true
	}
	for _, oldKey := range created[:2] {
		if keySet[oldKey] || keySet[ManifestKey(oldKey)] {
			t.Errorf("old backup %s or its manifest was not pruned; keys=%v", oldKey, keys)
		}
	}
	for _, keptKey := range created[2:] {
		if !keySet[keptKey] || !keySet[ManifestKey(keptKey)] {
			t.Errorf("expected kept backup %s and manifest to exist; keys=%v", keptKey, keys)
		}
	}
	if !keySet["app-a/unrelated.txt"] || !keySet["other-prefix/mzinbox-mail-20260101T000000Z-v0.21.0.tar.gz.age"] {
		t.Errorf("pruning touched unrelated objects! keys=%v", keys)
	}
}

func TestSchedulerAndNonOverlap(t *testing.T) {
	s3srv := newFakeS3(t)
	m, _, _ := testManager(t, s3srv, "sched")
	ctx := t.Context()

	cfg, _ := m.LoadConfig(ctx)
	cfg.Schedule = ScheduleDaily
	cfg.Hour = 4
	if _, err := m.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// Outside scheduled hour -> does not run.
	m.now = func() time.Time { return time.Date(2026, 12, 8, 3, 30, 0, 0, time.UTC) }
	if ran, err := m.MaybeRunScheduled(ctx); err != nil || ran {
		t.Fatalf("expected no run at 03:30, got ran=%v err=%v", ran, err)
	}

	// Block the first backup mid-upload to prove a concurrent backup/scheduler call never overlaps.
	startedPut := make(chan struct{}, 1)
	releasePut := make(chan struct{})
	var putOnce sync.Once
	s3srv.mu.Lock()
	s3srv.putHook = func(string) {
		putOnce.Do(func() {
			startedPut <- struct{}{}
			<-releasePut
		})
	}
	s3srv.mu.Unlock()

	m.now = func() time.Time { return time.Date(2026, 12, 8, 4, 5, 0, 0, time.UTC) }
	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		_, firstErr = m.RunBackup(ctx)
	}()

	<-startedPut

	// Manual trigger while running must immediately return ErrBusy.
	if _, err := m.RunBackup(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy for overlapping manual backup, got %v", err)
	}
	// Scheduled tick while running must skip cleanly without blocking or overlapping.
	if ran, err := m.MaybeRunScheduled(ctx); err != nil || ran {
		t.Fatalf("expected scheduled tick to skip while busy, got ran=%v err=%v", ran, err)
	}

	close(releasePut)
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("first backup failed: %v", firstErr)
	}

	// Same hour slot after successful backup must not double-run.
	if ran, err := m.MaybeRunScheduled(ctx); err != nil || ran {
		t.Fatalf("expected no duplicate scheduled run in same hour, got ran=%v err=%v", ran, err)
	}

	// Next day at 04:01 -> runs once via scheduler.
	m.now = func() time.Time { return time.Date(2026, 12, 9, 4, 1, 0, 0, time.UTC) }
	if ran, err := m.MaybeRunScheduled(ctx); err != nil || !ran {
		t.Fatalf("expected scheduled run next day at 04:01, got ran=%v err=%v", ran, err)
	}
	// Second tick in same slot -> skipped.
	if ran, err := m.MaybeRunScheduled(ctx); err != nil || ran {
		t.Fatalf("expected second tick at 04:01 to skip, got ran=%v err=%v", ran, err)
	}

	// Verify NextRun calculation for daily and weekly.
	nextDaily := cfg.NextRun(time.Date(2026, 12, 9, 4, 1, 0, 0, time.UTC))
	wantDaily := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	if !nextDaily.Equal(wantDaily) {
		t.Fatalf("NextRun daily = %v, want %v", nextDaily, wantDaily)
	}
	cfg.Schedule = ScheduleWeekly
	cfg.Weekday = int(time.Sunday)
	// 2026-12-09 is a Wednesday -> next Sunday is 2026-12-13 at 04:00.
	nextWeekly := cfg.NextRun(time.Date(2026, 12, 9, 4, 1, 0, 0, time.UTC))
	wantWeekly := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)
	if !nextWeekly.Equal(wantWeekly) {
		t.Fatalf("NextRun weekly = %v, want %v", nextWeekly, wantWeekly)
	}
}
