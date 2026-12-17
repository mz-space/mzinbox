package mailbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mzinbox/internal/config"
	"mzinbox/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func makeRawEmail(to, subject, code string) string {
	return "From: Notice <noreply@service.test>\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: " + time.Now().UTC().Add(-time.Minute).Format(time.RFC1123Z) + "\r\n" +
		"\r\nYour verification code is " + code + "\r\n"
}

func TestValidateMZPanelBaseURL(t *testing.T) {
	good := map[string]string{
		"":                                DefaultMZPanelBaseURL,
		"   ":                             DefaultMZPanelBaseURL,
		"https://api.mzpanel.com/":        "https://api.mzpanel.com",
		"https://PANEL.Example.COM/api/":  "https://panel.example.com/api",
		"http://localhost:8080/":          "http://localhost:8080",
		"http://127.0.0.1:9001":           "http://127.0.0.1:9001",
		"http://[::1]:9001/":              "http://[::1]:9001",
	}
	for in, want := range good {
		got, err := ValidateMZPanelBaseURL(in)
		if err != nil || got != want {
			t.Errorf("ValidateMZPanelBaseURL(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	bad := []string{
		"http://api.mzpanel.com",
		"http://192.168.1.10:8080",
		"ftp://api.mzpanel.com",
		"https://user:pass@api.mzpanel.com",
		"https://api.mzpanel.com?foo=bar",
		"https://api.mzpanel.com#frag",
		"not-a-url",
	}
	for _, in := range bad {
		if got, err := ValidateMZPanelBaseURL(in); err == nil {
			t.Errorf("ValidateMZPanelBaseURL(%q) = %q, want error", in, got)
		}
	}
}

func TestMZPanelListAllAndFolders(t *testing.T) {
	const wantTok = "mzp_secret_list_token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+wantTok {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad token"}}`))
			return
		}
		switch r.URL.Path {
		case "/v1/servers/mail/all":
			_, _ = w.Write([]byte(`{
				"servers": [
					{
						"server_id": "srv-eu-1",
						"server_name": "EU Mail 1",
						"is_online": true,
						"domains": ["example.com"],
						"mailboxes": [
							{"kind":"user","address":"alice@example.com","name":"Alice","status":"active"},
							{"kind":"shared","address":"support@example.com","name":"Support","status":"active"}
						],
						"aliases": []
					},
					{
						"server_id": 42,
						"server_name": "Backup Node",
						"is_online": false,
						"domains": ["backup.test"],
						"mailboxes": [
							{"kind":"user","address":"ops@backup.test","name":"Ops","status":"active"}
						]
					}
				]
			}`))
		case "/v1/mail/servers/srv-eu-1/mailboxes/alice@example.com/folders":
			_, _ = w.Write([]byte(`{"folders":[{"name":"INBOX","role":"inbox","total":12,"unread":3}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := NewMZPanelClient(srv.URL, wantTok)
	if err != nil {
		t.Fatal(err)
	}
	servers, err := c.ListAllMail(t.Context())
	if err != nil {
		t.Fatalf("ListAllMail: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("servers = %d, want 2", len(servers))
	}
	if servers[0].ServerID != "srv-eu-1" || !servers[0].IsOnline || len(servers[0].Mailboxes) != 2 || servers[0].Mailboxes[1].Kind != "shared" {
		t.Errorf("server[0] = %+v", servers[0])
	}
	if servers[1].ServerID != "42" || servers[1].IsOnline {
		t.Errorf("server[1] = %+v", servers[1])
	}
	folders, err := c.ListFolders(t.Context(), "srv-eu-1", "alice@example.com")
	if err != nil || len(folders) != 1 || folders[0].Name != "INBOX" || folders[0].Unread != 3 {
		t.Fatalf("ListFolders = %+v, %v", folders, err)
	}
}

func TestMZPanelSyncSincePagingAndNoRefetch(t *testing.T) {
	type fakeMsg struct {
		uid uint32
		raw string
	}
	var mu sync.Mutex
	msgs := []fakeMsg{
		{uid: 1, raw: makeRawEmail("alice@example.com", "One", "111111")},
		{uid: 2, raw: makeRawEmail("alice@example.com", "Two", "222222")},
		{uid: 3, raw: makeRawEmail("alice@example.com", "Three", "333333")},
	}
	var validity uint32 = 10
	rawHits := map[uint32]int{}
	var sinceQueries []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		base := "/v1/mail/servers/srv-1/mailboxes/alice@example.com/messages"
		if r.URL.Path == base {
			if s := r.URL.Query().Get("since"); s != "" {
				sinceQueries = append(sinceQueries, s)
				sinceVal, _ := strconv.ParseUint(s, 10, 32)
				var matched []MZPanelMessageSummary
				for _, m := range msgs {
					if m.uid >= uint32(sinceVal) {
						matched = append(matched, MZPanelMessageSummary{
							UID:  m.uid,
							Date: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
						})
					}
				}
				// Page 2 items at a time to exercise multi-page ?since= looping.
				if len(matched) > 2 {
					matched = matched[:2]
				}
				uidNext := msgs[len(msgs)-1].uid + 1
				_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
					Messages:    matched,
					Total:       len(msgs),
					UIDValidity: validity,
					UIDNext:     uidNext,
				})
				return
			}
			// Newest-first page mode.
			var desc []MZPanelMessageSummary
			for i := len(msgs) - 1; i >= 0; i-- {
				desc = append(desc, MZPanelMessageSummary{
					UID:  msgs[i].uid,
					Date: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
				})
			}
			uidNext := msgs[len(msgs)-1].uid + 1
			_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
				Messages:    desc,
				Total:       len(msgs),
				UIDValidity: validity,
				UIDNext:     uidNext,
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, base+"/") && r.URL.Query().Get("format") == "raw" {
			uidStr := strings.TrimPrefix(r.URL.Path, base+"/")
			u64, _ := strconv.ParseUint(uidStr, 10, 32)
			uid := uint32(u64)
			rawHits[uid]++
			for _, m := range msgs {
				if m.uid == uid {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"uid":     uid,
						"raw_b64": base64.StdEncoding.EncodeToString([]byte(m.raw)),
					})
					return
				}
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st := openTestStore(t)
	tokID, err := st.SaveMZPanelToken(t.Context(), 1, srv.URL, "tok-abc")
	if err != nil {
		t.Fatal(err)
	}
	mbID, err := st.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: 1, Kind: "mzpanel", Auth: "token", Email: "alice@example.com",
		Host: srv.URL, Username: "alice@example.com", MZPanelTokenID: tokID,
		ServerID: "srv-1", ServerName: "EU 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := st.Mailbox(t.Context(), mbID)
	sy := NewSyncer(st, NewOAuth(config.Config{}, st), func() (int, int, int) { return 1440, 10, 50 })
	client, err := NewMZPanelClient(srv.URL, "tok-abc")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Initial sync fetches UIDs 1..3.
	if err := sy.SyncMZPanelInbox(t.Context(), client, m); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if n := st.MailboxMessageCount(t.Context(), mbID); n != 3 {
		t.Fatalf("after initial sync: %d messages, want 3", n)
	}
	v, last, err := st.MailboxFolderState(t.Context(), mbID, "INBOX")
	if err != nil || v != 10 || last != 3 {
		t.Fatalf("folder state = (%d, %d, %v), want (10, 3, nil)", v, last, err)
	}

	// 2. Idle poll with no new mail sends ?since=4 and fetches 0 raw messages.
	if err := sy.SyncMZPanelInbox(t.Context(), client, m); err != nil {
		t.Fatalf("idle sync: %v", err)
	}

	// 3. Add 3 more messages (UIDs 4, 5, 6); server returns 2 per ?since page.
	mu.Lock()
	msgs = append(msgs,
		fakeMsg{uid: 4, raw: makeRawEmail("alice@example.com", "Four", "444444")},
		fakeMsg{uid: 5, raw: makeRawEmail("alice@example.com", "Five", "555555")},
		fakeMsg{uid: 6, raw: makeRawEmail("alice@example.com", "Six", "666666")},
	)
	mu.Unlock()
	if err := sy.SyncMZPanelInbox(t.Context(), client, m); err != nil {
		t.Fatalf("incremental sync: %v", err)
	}
	if n := st.MailboxMessageCount(t.Context(), mbID); n != 6 {
		t.Fatalf("after incremental sync: %d messages, want 6", n)
	}

	// Verify since paging queried 4, then 4, then 6 (for 2nd page).
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(sinceQueries, ",") != "4,4,6" {
		t.Errorf("since queries = %v, want [4 4 6]", sinceQueries)
	}
	for uid := uint32(1); uid <= 6; uid++ {
		if rawHits[uid] != 1 {
			t.Errorf("raw fetch count for UID %d = %d, want 1", uid, rawHits[uid])
		}
	}
}

func TestMZPanelUIDValidityReset(t *testing.T) {
	const totalMsgs = 210
	var pagesRequested []int
	var rawFetched atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/v1/mail/servers/srv-1/mailboxes/reset@example.com/messages"
		if r.URL.Path == base {
			if r.URL.Query().Get("since") != "" {
				// Return new uid_validity=200 to trigger newest-200 resync.
				_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
					Messages:    nil,
					Total:       totalMsgs,
					UIDValidity: 200,
					UIDNext:     totalMsgs + 1,
				})
				return
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			pageSize, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
			pagesRequested = append(pagesRequested, page)
			start := totalMsgs - page*pageSize
			var out []MZPanelMessageSummary
			for i := 0; i < pageSize && start-i >= 1; i++ {
				uid := uint32(start - i)
				out = append(out, MZPanelMessageSummary{
					UID:  uid,
					Date: time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
				})
			}
			_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
				Messages:    out,
				Total:       totalMsgs,
				UIDValidity: 200,
				UIDNext:     totalMsgs + 1,
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, base+"/") && r.URL.Query().Get("format") == "raw" {
			rawFetched.Add(1)
			uidStr := strings.TrimPrefix(r.URL.Path, base+"/")
			raw := makeRawEmail("reset@example.com", "Msg "+uidStr, "999999")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw_b64": base64.StdEncoding.EncodeToString([]byte(raw)),
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st := openTestStore(t)
	tokID, _ := st.SaveMZPanelToken(t.Context(), 1, srv.URL, "tok-reset")
	mbID, _ := st.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: 1, Kind: "mzpanel", Auth: "token", Email: "reset@example.com",
		Host: srv.URL, Username: "reset@example.com", MZPanelTokenID: tokID,
		ServerID: "srv-1", ServerName: "Node 1",
	})
	// Seed previous folder state with old uid_validity=100.
	st.SaveMailboxFolderState(t.Context(), mbID, "INBOX", 100, 5)
	m, _ := st.Mailbox(t.Context(), mbID)

	sy := NewSyncer(st, NewOAuth(config.Config{}, st), func() (int, int, int) { return 1440, 10, 250 })
	client, _ := NewMZPanelClient(srv.URL, "tok-reset")

	if err := sy.SyncMZPanelInbox(t.Context(), client, m); err != nil {
		t.Fatalf("resync: %v", err)
	}
	if len(pagesRequested) != 2 || pagesRequested[0] != 0 || pagesRequested[1] != 1 {
		t.Errorf("pagesRequested = %v, want [0 1]", pagesRequested)
	}
	if got := rawFetched.Load(); got != 200 {
		t.Errorf("rawFetched = %d, want 200", got)
	}
	v, last, err := st.MailboxFolderState(t.Context(), mbID, "INBOX")
	if err != nil || v != 200 || last != totalMsgs {
		t.Errorf("folder state after reset = (%d, %d, %v), want (200, %d, nil)", v, last, err, totalMsgs)
	}
}

func TestMZPanel401NeedsAttentionAndTokenRedaction(t *testing.T) {
	const secretTok = "mzp_super_secret_token_xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"invalid_token","message":"token %s was revoked"}}`, secretTok)
	}))
	defer srv.Close()

	c, err := NewMZPanelClient(srv.URL, secretTok)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ListAllMail(t.Context())
	var mzErr *MZPanelError
	if !errors.As(err, &mzErr) || !mzErr.IsAuthError() {
		t.Fatalf("expected auth MZPanelError, got %v", err)
	}
	if strings.Contains(err.Error(), secretTok) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Errorf("token leaked in error: %q", err.Error())
	}

	// Verify Syncer marks mailbox as needs_attention without leaking token.
	st := openTestStore(t)
	tokID, _ := st.SaveMZPanelToken(t.Context(), 1, srv.URL, secretTok)
	mbID, _ := st.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: 1, Kind: "mzpanel", Auth: "token", Email: "revoked@example.com",
		Host: srv.URL, Username: "revoked@example.com", MZPanelTokenID: tokID,
		ServerID: "srv-1", ServerName: "Node 1",
	})
	sy := NewSyncer(st, NewOAuth(config.Config{}, st), func() (int, int, int) { return 1440, 10, 50 })
	sy.SetMZPanelPoll(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sy.Start(ctx)

	var got store.Mailbox
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		got, _ = st.Mailbox(t.Context(), mbID)
		if got.Status == "needs_attention" {
			break
		}
	}
	if got.Status != "needs_attention" {
		t.Fatalf("status = %q (err=%q), want needs_attention", got.Status, got.LastError)
	}
	if strings.Contains(got.LastError, secretTok) {
		t.Errorf("token leaked into last_error: %q", got.LastError)
	}
}

func TestMZPanel429RetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"servers":[]}`))
	}))
	defer srv.Close()

	c, err := NewMZPanelClient(srv.URL, "tok-429")
	if err != nil {
		t.Fatal(err)
	}
	var slept []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	if _, err := c.ListAllMail(t.Context()); err != nil {
		t.Fatalf("ListAllMail after 429 retry: %v", err)
	}
	if len(slept) != 1 || slept[0] != 7*time.Second {
		t.Errorf("slept = %v, want [7s]", slept)
	}

	// Long Retry-After (HTTP-date > inline retry limit) returns typed rate-limit error.
	fixedNow := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	srvLong := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", fixedNow.Add(2*time.Minute).Format(http.TimeFormat))
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"too many requests"}}`))
	}))
	defer srvLong.Close()
	c2, _ := NewMZPanelClient(srvLong.URL, "tok-429")
	c2.now = func() time.Time { return fixedNow }
	_, err = c2.ListAllMail(t.Context())
	var mzErr *MZPanelError
	if !errors.As(err, &mzErr) || !mzErr.IsRateLimit() || mzErr.RetryAfter != 2*time.Minute {
		t.Fatalf("long 429 = %v (err=%+v), want RetryAfter=2m", err, mzErr)
	}
}

func TestMZPanelOfflineServerQuietSkip(t *testing.T) {
	var online atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !online.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"server_offline","message":"server is offline"}}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/messages") {
			_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
				Messages:    []MZPanelMessageSummary{{UID: 1, Date: time.Now().UTC().Format(time.RFC3339)}},
				Total:       1,
				UIDValidity: 1,
				UIDNext:     2,
			})
			return
		}
		raw := makeRawEmail("offline@example.com", "Back online", "555555")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"raw_b64": base64.StdEncoding.EncodeToString([]byte(raw)),
		})
	}))
	defer srv.Close()

	st := openTestStore(t)
	tokID, _ := st.SaveMZPanelToken(t.Context(), 1, srv.URL, "tok-off")
	mbID, _ := st.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: 1, Kind: "mzpanel", Auth: "token", Email: "offline@example.com",
		Host: srv.URL, Username: "offline@example.com", MZPanelTokenID: tokID,
		ServerID: "srv-off", ServerName: "Offline Node",
	})
	sy := NewSyncer(st, NewOAuth(config.Config{}, st), func() (int, int, int) { return 1440, 10, 50 })
	sy.SetMZPanelPoll(25 * time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sy.Start(ctx)

	time.Sleep(100 * time.Millisecond)
	got, _ := st.Mailbox(t.Context(), mbID)
	if got.Status == "error" || got.Status == "needs_attention" {
		t.Fatalf("offline server should be skipped quietly, got status=%q err=%q", got.Status, got.LastError)
	}

	online.Store(true)
	sy.Wake(mbID)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		got, _ = st.Mailbox(t.Context(), mbID)
		if got.Status == "ok" && st.MailboxMessageCount(t.Context(), mbID) == 1 {
			return
		}
	}
	t.Fatalf("did not recover after server came online: status=%q msgs=%d", got.Status, st.MailboxMessageCount(t.Context(), mbID))
}

func TestMZPanelRawSizeCap(t *testing.T) {
	big := make([]byte, (10<<20)+1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			_ = json.NewEncoder(w).Encode(MZPanelMessagesResp{
				Messages:    []MZPanelMessageSummary{{UID: 9, Date: time.Now().UTC().Format(time.RFC3339)}},
				Total:       1,
				UIDValidity: 1,
				UIDNext:     10,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"raw_b64": base64.StdEncoding.EncodeToString(big),
		})
	}))
	defer srv.Close()

	c, _ := NewMZPanelClient(srv.URL, "tok-big")
	if _, err := c.GetRawMessage(t.Context(), "srv-1", "big@example.com", "INBOX", 9); !errors.Is(err, ErrMZPanelTooBig) {
		t.Fatalf("GetRawMessage(>10MiB) = %v, want ErrMZPanelTooBig", err)
	}

	// Syncer should skip oversized message cleanly and still advance cursor past UID 9.
	st := openTestStore(t)
	tokID, _ := st.SaveMZPanelToken(t.Context(), 1, srv.URL, "tok-big")
	mbID, _ := st.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: 1, Kind: "mzpanel", Auth: "token", Email: "big@example.com",
		Host: srv.URL, Username: "big@example.com", MZPanelTokenID: tokID,
		ServerID: "srv-1", ServerName: "Big Node",
	})
	m, _ := st.Mailbox(t.Context(), mbID)
	sy := NewSyncer(st, NewOAuth(config.Config{}, st), func() (int, int, int) { return 1440, 10, 50 })
	if err := sy.SyncMZPanelInbox(t.Context(), c, m); err != nil {
		t.Fatalf("SyncMZPanelInbox oversized = %v", err)
	}
	if n := st.MailboxMessageCount(t.Context(), mbID); n != 0 {
		t.Errorf("oversized message stored: %d", n)
	}
	if _, last, err := st.MailboxFolderState(t.Context(), mbID, "INBOX"); err != nil || last != 9 {
		t.Errorf("cursor did not advance past oversized UID: last=%d err=%v", last, err)
	}
}
