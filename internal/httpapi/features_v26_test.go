package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mzinbox/internal/notify"
	"mzinbox/internal/store"
)

func TestNotifyPushWatchlistAndSSRF(t *testing.T) {
	// SSRF validation must block non-public hosts when AllowLoopback is false.
	notify.AllowLoopback = false
	if err := notify.ValidateTarget("webhook", "https://169.254.169.254/latest"); err == nil {
		t.Fatal("expected SSRF block for metadata IP")
	}
	if err := notify.ValidateTarget("webhook", "http://127.0.0.1:8080/hook"); err == nil {
		t.Fatal("expected block for loopback HTTP webhook")
	}

	// Enable loopback for local httptest webhook verification.
	notify.AllowLoopback = true
	t.Cleanup(func() { notify.AllowLoopback = false })

	var mu sync.Mutex
	var gotBodies [][]byte
	var gotSigs []string
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBodies = append(gotBodies, b)
		gotSigs = append(gotSigs, r.Header.Get("X-MZInbox-Signature"))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer hookSrv.Close()

	a, web, _ := testSetup(t)
	u1 := newAdmin(t, web.URL)
	if code, out := u1.do("POST", "/api/auth/signup", `{"email":"push1@example.com","password":"correct-horse-11"}`); code != 200 {
		t.Fatalf("signup u1 = %d %v", code, out)
	}
	u2 := newAdmin(t, web.URL)
	if code, out := u2.do("POST", "/api/auth/signup", `{"email":"push2@example.com","password":"correct-horse-22"}`); code != 200 {
		t.Fatalf("signup u2 = %d %v", code, out)
	}

	// Create a webhook rule with HMAC signing secret and keyword watchlist.
	const sec = "my-webhook-hmac-secret"
	code, out := u1.do("POST", "/api/me/notify", mustJSON(map[string]any{
		"name":       "Security alerts",
		"kind":       "webhook",
		"url":        hookSrv.URL + "/hook",
		"secret":     sec,
		"scope_type": "all",
		"trigger":    "codes_or_keywords",
		"keywords":   []string{"suspended", "payment failed"},
	}))
	if code != 200 {
		t.Fatalf("POST /api/me/notify = %d %v", code, out)
	}
	rules := out["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("rules len = %d", len(rules))
	}
	ruleID := int64(rules[0].(map[string]any)["id"].(float64))

	// User 2 must not be able to test or delete User 1's rule.
	if c, _ := u2.do("POST", fmt.Sprintf("/api/me/notify/%d/test", ruleID), `{}`); c != 404 {
		t.Fatalf("u2 test u1 rule = %d, want 404", c)
	}
	if c, _ := u2.do("DELETE", fmt.Sprintf("/api/me/notify/%d", ruleID), ""); c != 404 {
		t.Fatalf("u2 delete u1 rule = %d, want 404", c)
	}

	// Trigger live test delivery and verify HMAC-SHA256 signature.
	if c, res := u1.do("POST", fmt.Sprintf("/api/me/notify/%d/test", ruleID), `{}`); c != 200 {
		t.Fatalf("test notify = %d %v", c, res)
	}
	mu.Lock()
	if len(gotBodies) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 webhook call, got %d", len(gotBodies))
	}
	mac := hmac.New(sha256.New, []byte(sec))
	mac.Write(gotBodies[0])
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSigs[0] != wantSig {
		mu.Unlock()
		t.Fatalf("signature = %q, want %q", gotSigs[0], wantSig)
	}
	mu.Unlock()

	// Create a private address for u1 and deliver an alert email matching keyword "suspended".
	c, addrOut := u1.do("POST", "/api/address", `{"name":"alerts-box","private":true}`)
	if c != 200 {
		t.Fatalf("create private address = %d %v", c, addrOut)
	}
	addr := addrOut["address"].(string)
	raw := "From: Meta Security <security@meta.com>\r\nTo: " + addr + "\r\nSubject: Ad account suspended\r\n\r\nYour account was suspended. Code 554433.\r\n"
	if err := a.Deliver(t.Context(), "security@meta.com", []string{addr}, []byte(raw), "test"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	// Wait asynchronously for worker pool to dispatch webhook.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(gotBodies)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotBodies) < 2 {
		t.Fatalf("expected async webhook dispatch, got %d calls", len(gotBodies))
	}
	var payload map[string]any
	_ = json.Unmarshal(gotBodies[1], &payload)
	if payload["code"] != "554433" {
		t.Errorf("webhook code = %v, want 554433", payload["code"])
	}
	kws, _ := payload["matched_keywords"].([]any)
	if len(kws) != 1 || kws[0] != "suspended" {
		t.Errorf("webhook matched_keywords = %v, want [suspended]", kws)
	}
}

func TestShareLinksAndWaitAPI(t *testing.T) {
	a, web, _ := testSetup(t)
	u1 := newAdmin(t, web.URL)
	if code, out := u1.do("POST", "/api/auth/signup", `{"email":"share1@example.com","password":"correct-horse-11"}`); code != 200 {
		t.Fatalf("signup u1 = %d %v", code, out)
	}
	user1, _ := a.Store.UserByEmail(t.Context(), "share1@example.com")

	// Seed a mailbox + message with OTP and secret body.
	mbID, err := a.Store.SaveMailbox(t.Context(), store.Mailbox{
		OwnerID: user1.ID, Kind: "gmail", Email: "team-ads@gmail.com", Label: "Ads #1", Group: "Ads",
		Host: "imap.gmail.com", Port: 993, Username: "team-ads@gmail.com", Secret: "super-secret-pw",
	})
	if err != nil {
		t.Fatalf("save mailbox: %v", err)
	}
	msgID, err := a.Store.Save(t.Context(), "team-ads@gmail.com", &store.Message{
		Summary: store.Summary{From: "Google <no-reply@google.com>", Subject: "Verification code", Snippet: "TOP SECRET BODY TEXT", Code: "918273"},
		Text:    "TOP SECRET BODY TEXT 918273",
		Raw:     []byte("raw"),
		MailboxID: mbID,
	}, 50)
	if err != nil {
		t.Fatalf("save msg: %v", err)
	}

	// 1. Create OTP-only share link with max_views = 2.
	code, shOut := u1.do("POST", "/api/me/shares", mustJSON(map[string]any{
		"label":       "VA login",
		"scope_type":  "mailbox",
		"scope_value": fmt.Sprintf("%d", mbID),
		"mode":        "otp_only",
		"ttl_minutes": 60,
		"max_views":   2,
	}))
	if code != 200 {
		t.Fatalf("POST /api/me/shares = %d %v", code, shOut)
	}
	created := shOut["created"].(map[string]any)
	shareURL := created["url"].(string)
	shareID := created["id"].(string)
	tok := shareURL[strings.LastIndex(shareURL, "/s/")+3:]

	// Public /s/{token} serves HTML page.
	resp, err := http.Get(web.URL + "/s/" + tok)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /s/{tok} = %v %v", resp, err)
	}
	_ = resp.Body.Close()

	// View #1: succeeds, returns OTP code, hides snippet/body, never exposes mailbox secret.
	r1, _ := http.Get(web.URL + "/api/share/" + tok)
	body1, _ := io.ReadAll(r1.Body)
	_ = r1.Body.Close()
	if r1.StatusCode != 200 {
		t.Fatalf("share view 1 = %d %s", r1.StatusCode, string(body1))
	}
	if strings.Contains(string(body1), "TOP SECRET BODY TEXT") || strings.Contains(string(body1), "super-secret-pw") {
		t.Fatalf("otp_only share leaked body or secret: %s", string(body1))
	}
	if !strings.Contains(string(body1), "918273") {
		t.Fatalf("otp_only share missing OTP code: %s", string(body1))
	}
	// Attempting to fetch message body on otp_only share must return 403.
	rBody, _ := http.Get(web.URL + "/api/share/" + tok + "/msg/" + msgID)
	_ = rBody.Body.Close()
	if rBody.StatusCode != 403 {
		t.Fatalf("otp_only msg detail = %d, want 403", rBody.StatusCode)
	}
	// Polling (?poll=1) must NOT consume view count.
	rPoll, _ := http.Get(web.URL + "/api/share/" + tok + "?poll=1")
	_ = rPoll.Body.Close()
	if rPoll.StatusCode != 200 {
		t.Fatalf("share poll = %d, want 200", rPoll.StatusCode)
	}
	// View #2 succeeds; View #3 hits max_views -> 410 Gone.
	r2, _ := http.Get(web.URL + "/api/share/" + tok)
	_ = r2.Body.Close()
	if r2.StatusCode != 200 {
		t.Fatalf("share view 2 = %d, want 200", r2.StatusCode)
	}
	r3, _ := http.Get(web.URL + "/api/share/" + tok)
	_ = r3.Body.Close()
	if r3.StatusCode != 410 {
		t.Fatalf("share view 3 (exhausted) = %d, want 410", r3.StatusCode)
	}
	// Delete/revoke share link.
	if c, _ := u1.do("DELETE", "/api/me/shares/"+shareID, ""); c != 200 {
		t.Fatalf("DELETE share = %d", c)
	}

	// 2. Test Personal API key read-only access to /api/me/mailboxes & /api/me/inbox (Extension Private Hub).
	c, keyOut := u1.do("POST", "/api/me/keys", `{"name":"Chrome Extension"}`)
	if c != 200 {
		t.Fatalf("create key = %d %v", c, keyOut)
	}
	apiSecret := keyOut["secret"].(string)
	reqKey, _ := http.NewRequest("GET", web.URL+"/api/me/inbox?group=Ads", nil)
	reqKey.Header.Set("X-API-Key", apiSecret)
	rkResp, err := http.DefaultClient.Do(reqKey)
	if err != nil || rkResp.StatusCode != 200 {
		t.Fatalf("API key GET /api/me/inbox = %v %v", rkResp, err)
	}
	rkBody, _ := io.ReadAll(rkResp.Body)
	_ = rkResp.Body.Close()
	if !strings.Contains(string(rkBody), "918273") {
		t.Fatalf("API key /api/me/inbox missing seeded message: %s", string(rkBody))
	}

	// 3. Test long-poll /api/inbox/{address}/wait wakes immediately when a message arrives.
	c, newAddr := u1.do("POST", "/api/address", `{"name":"wait-otp"}`)
	if c != 200 {
		t.Fatalf("create wait addr = %d", c)
	}
	waitAddr := newAddr["address"].(string)
	start := time.Now()
	done := make(chan []byte, 1)
	go func() {
		r, err := http.Get(web.URL + "/api/inbox/" + waitAddr + "/wait?timeout=5&has_code=1")
		if err != nil {
			done <- nil
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		done <- b
	}()
	time.Sleep(120 * time.Millisecond)
	waitRaw := "From: App <no-reply@app.test>\r\nTo: " + waitAddr + "\r\nSubject: Your OTP\r\n\r\nUse 778899 now.\r\n"
	if err := a.Deliver(t.Context(), "no-reply@app.test", []string{waitAddr}, []byte(waitRaw), "test"); err != nil {
		t.Fatalf("deliver wait msg: %v", err)
	}
	got := <-done
	elapsed := time.Since(start)
	if !strings.Contains(string(got), "778899") || !strings.Contains(string(got), `"timeout":false`) {
		t.Fatalf("wait API response = %s", string(got))
	}
	if elapsed > 2*time.Second {
		t.Fatalf("wait API took too long (%v); broker did not wake immediately", elapsed)
	}
}
