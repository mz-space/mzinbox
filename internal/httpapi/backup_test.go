package httpapi

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestFakeS3(t *testing.T) *httptest.Server {
	t.Helper()
	type obj struct {
		data    []byte
		modTime time.Time
		etag    string
	}
	var mu sync.Mutex
	store := map[string]*obj{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/")
		bucket, key, hasKey := strings.Cut(trimmed, "/")
		full := bucket + "/" + key
		switch r.Method {
		case http.MethodGet:
			if !hasKey || key == "" {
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
				mu.Lock()
				var items []contents
				for k, o := range store {
					bkt, okKey, _ := strings.Cut(k, "/")
					if bkt != bucket || !strings.HasPrefix(okKey, prefix) {
						continue
					}
					items = append(items, contents{
						Key: okKey, LastModified: o.modTime.UTC().Format(time.RFC3339),
						ETag: `"` + o.etag + `"`, Size: int64(len(o.data)),
					})
				}
				mu.Unlock()
				sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
				w.Header().Set("Content-Type", "application/xml")
				_ = xml.NewEncoder(w).Encode(listResp{Name: bucket, Prefix: prefix, KeyCount: len(items), Contents: items})
				return
			}
			mu.Lock()
			o, ok := store[full]
			mu.Unlock()
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
				return
			}
			w.Header().Set("ETag", `"`+o.etag+`"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
			_, _ = w.Write(o.data)
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			sum := md5.Sum(b)
			etag := hex.EncodeToString(sum[:])
			mu.Lock()
			store[full] = &obj{data: b, modTime: time.Now().UTC(), etag: etag}
			mu.Unlock()
			w.Header().Set("ETag", `"`+etag+`"`)
			w.WriteHeader(200)
		case http.MethodDelete:
			mu.Lock()
			delete(store, full)
			mu.Unlock()
			w.WriteHeader(204)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAdminBackupAPI(t *testing.T) {
	a, web, _ := testSetup(t)
	ad := newAdmin(t, web.URL)
	s3srv := newTestFakeS3(t)

	// Unauthenticated access must fail.
	if code, _ := ad.do("GET", "/admin/api/backup", ""); code != 401 {
		t.Fatalf("unauthenticated GET /admin/api/backup = %d, want 401", code)
	}

	// Sign in as admin.
	if code, body := ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`); code != 200 {
		t.Fatalf("login = %d: %v", code, body)
	}

	// Save backup configuration.
	cfgJSON, _ := json.Marshal(map[string]any{
		"provider":          "custom",
		"endpoint":          s3srv.URL,
		"region":            "us-east-1",
		"bucket":            "mzb",
		"access_key_id":     "ak_test",
		"secret_access_key": "top-secret-9999",
		"prefix":            "backups",
		"path_style":        true,
		"passphrase":        "my-backup-passphrase",
		"schedule":          "daily",
		"hour":              2,
		"keep":              14,
	})
	code, out := ad.do("PUT", "/admin/api/backup", string(cfgJSON))
	if code != 200 {
		t.Fatalf("PUT /admin/api/backup = %d: %v", code, out)
	}
	rawOut, _ := json.Marshal(out)
	bodyStr := string(rawOut)
	if strings.Contains(bodyStr, "top-secret-9999") || strings.Contains(bodyStr, "my-backup-passphrase") {
		t.Fatalf("secrets leaked in PUT response: %s", bodyStr)
	}
	if !strings.Contains(bodyStr, `"secret_last4":"9999"`) || !strings.Contains(bodyStr, `"ready":true`) {
		t.Fatalf("expected secret_last4 and ready:true in response: %s", bodyStr)
	}

	// Test connection using saved credentials.
	if code, out := ad.do("POST", "/admin/api/backup/test", `{}`); code != 200 {
		t.Fatalf("POST /admin/api/backup/test = %d: %v", code, out)
	}

	// Deliver a message before backup so we can verify restore via HTTP API.
	if err := a.Deliver(t.Context(), "alice@sender.test", []string{"bob@mail.example.test"}, []byte("From: alice@sender.test\r\nSubject: Before Backup\r\n\r\nhello"), "test"); err != nil {
		t.Fatal(err)
	}

	// Run backup now.
	code, out = ad.do("POST", "/admin/api/backup/run", `{}`)
	if code != 200 {
		t.Fatalf("POST /admin/api/backup/run = %d: %v", code, out)
	}
	bakMap, _ := out["backup"].(map[string]any)
	bakKey, _ := bakMap["key"].(string)
	bakSizeF, _ := bakMap["size"].(float64)
	bakSize := int64(bakSizeF)
	if bakKey == "" || bakSize <= 0 {
		t.Fatalf("unexpected run response: %v", out)
	}

	// List backups.
	code, out = ad.do("GET", "/admin/api/backup/list", "")
	listRaw, _ := json.Marshal(out)
	if code != 200 || !strings.Contains(string(listRaw), bakKey) {
		t.Fatalf("GET /admin/api/backup/list = %d: %s", code, listRaw)
	}

	// Download backup archive to browser.
	dlReq, _ := http.NewRequest("GET", web.URL+"/admin/api/backup/download?key="+bakKey, nil)
	dlRes, err := ad.c.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlRes.Body)
	dlRes.Body.Close()
	if dlRes.StatusCode != 200 || int64(len(dlBytes)) != bakSize {
		t.Fatalf("download = %d len=%d want=%d", dlRes.StatusCode, len(dlBytes), bakSize)
	}

	// Deliver another message after backup.
	if err := a.Deliver(t.Context(), "eve@sender.test", []string{"after@mail.example.test"}, []byte("Subject: After\r\n\r\npost"), "test"); err != nil {
		t.Fatal(err)
	}

	// Restore requires typing RESTORE and entering the passphrase.
	if code, _ := ad.do("POST", "/admin/api/backup/restore", `{"key":"`+bakKey+`","passphrase":"my-backup-passphrase","confirm":"wrong"}`); code != 400 {
		t.Fatalf("expected 400 without RESTORE confirmation, got %d", code)
	}
	if code, _ := ad.do("POST", "/admin/api/backup/restore", `{"key":"`+bakKey+`","passphrase":"bad-pass","confirm":"RESTORE"}`); code != 400 {
		t.Fatalf("expected 400 on wrong passphrase, got %d", code)
	}

	// Valid restore from bucket key.
	code, out = ad.do("POST", "/admin/api/backup/restore", `{"key":"`+bakKey+`","passphrase":"my-backup-passphrase","confirm":"RESTORE"}`)
	if code != 200 {
		t.Fatalf("POST /admin/api/backup/restore = %d: %v", code, out)
	}

	// Verify restored state via live store / API.
	if msgs, _ := a.Store.Inbox(t.Context(), "bob@mail.example.test"); len(msgs) != 1 {
		t.Fatalf("expected bob's message after restore, got %+v", msgs)
	}
	if msgs, _ := a.Store.Inbox(t.Context(), "after@mail.example.test"); len(msgs) != 0 {
		t.Fatalf("expected post-backup message gone after restore, got %+v", msgs)
	}

	// Also verify upload restore endpoint via multipart/form-data.
	if err := a.Deliver(t.Context(), "eve@sender.test", []string{"upload-check@mail.example.test"}, []byte("Subject: Temp\r\n\r\nhi"), "test"); err != nil {
		t.Fatal(err)
	}
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("passphrase", "my-backup-passphrase")
	_ = mw.WriteField("confirm", "RESTORE")
	fw, _ := mw.CreateFormFile("file", "backup.tar.gz.age")
	_, _ = fw.Write(dlBytes)
	_ = mw.Close()

	upReq, _ := http.NewRequest("POST", web.URL+"/admin/api/backup/restore-upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRes, err := ad.c.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	upBody, _ := io.ReadAll(upRes.Body)
	upRes.Body.Close()
	if upRes.StatusCode != 200 {
		t.Fatalf("POST /admin/api/backup/restore-upload = %d: %s", upRes.StatusCode, upBody)
	}
	if msgs, _ := a.Store.Inbox(t.Context(), "upload-check@mail.example.test"); len(msgs) != 0 {
		t.Fatalf("expected upload-check message gone after upload restore, got %+v", msgs)
	}
}
