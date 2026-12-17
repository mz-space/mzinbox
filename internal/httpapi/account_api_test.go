package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const testMail = "From: Shop <noreply@shop.test>\r\nSubject: code\r\n\r\nYour code is 123456\r\n"

func TestUserTierLimits(t *testing.T) {
	_, web, _ := testSetup(t)
	anon := newAdmin(t, web.URL)
	codes := []int{}
	for i := range 3 {
		c, _ := anon.do("POST", "/api/address", fmt.Sprintf(`{"name":"anon%d"}`, i))
		codes = append(codes, c)
	}
	if codes[2] != 429 {
		t.Fatalf("anonymous 3rd address = %v, want 429", codes)
	}
	u := newAdmin(t, web.URL)
	u.do("POST", "/api/auth/signup", `{"email":"lim@example.com","password":"correct-horse-4"}`)
	for i := range 5 {
		if c, out := u.do("POST", "/api/address", fmt.Sprintf(`{"name":"user%d"}`, i)); c != 200 {
			t.Fatalf("signed-in address %d = %d %v", i, c, out)
		}
	}
	if _, out := u.do("GET", "/api/me/addresses", ""); len(out["addresses"].([]any)) != 5 {
		t.Errorf("history = %v", out["addresses"])
	}
}

func TestPersonalKeysAndPrivateAddresses(t *testing.T) {
	a, web, _ := testSetup(t)
	u1 := newAdmin(t, web.URL)
	u1.do("POST", "/api/auth/signup", `{"email":"owner@example.com","password":"correct-horse-5"}`)
	u2 := newAdmin(t, web.URL)
	u2.do("POST", "/api/auth/signup", `{"email":"other@example.com","password":"correct-horse-6"}`)

	c, out := u1.do("POST", "/api/me/keys", `{"name":"CI"}`)
	secret, _ := out["secret"].(string)
	if c != 200 || !strings.HasPrefix(secret, "mzt_") {
		t.Fatalf("create key = %d %v", c, out)
	}
	ad := newAdmin(t, web.URL)
	ad.do("POST", "/admin/api/login", `{"password":"correct-horse-battery"}`)
	if _, ks := ad.do("GET", "/admin/api/keys", ""); len(ks["keys"].([]any)) != 0 {
		t.Errorf("admin sees user keys: %v", ks["keys"])
	}
	kid := out["keys"].([]any)[0].(map[string]any)["id"].(string)
	if c, _ := u2.do("DELETE", "/api/me/keys/"+kid, ""); c != 404 {
		t.Errorf("other user deleted key: %d", c)
	}

	addr := "secret.box@mail.example.test"
	u1.do("POST", "/api/address", `{"name":"secret.box"}`)
	if c, _ := u1.do("PATCH", "/api/me/addresses/"+url.PathEscape(addr), `{"private":true}`); c != 200 {
		t.Fatalf("make private = %d", c)
	}
	if c, _ := u2.do("PATCH", "/api/me/addresses/"+url.PathEscape(addr), `{"private":true}`); c != 404 {
		t.Errorf("u2 privatized u1's address: %d", c)
	}
	if err := a.Deliver(t.Context(), "noreply@shop.test", []string{addr}, []byte(testMail), "test"); err != nil {
		t.Fatal(err)
	}
	read := func(c *adminClient, key string) int {
		req, _ := http.NewRequest("GET", web.URL+"/api/inbox/"+url.PathEscape(addr), nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		var r *http.Response
		var err error
		if c != nil {
			r, err = c.c.Do(req)
		} else {
			r, err = http.DefaultClient.Do(req)
		}
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := read(u1, ""); c != 200 {
		t.Errorf("owner by session = %d", c)
	}
	if c := read(nil, secret); c != 200 {
		t.Errorf("owner by key = %d", c)
	}
	if c := read(u2, ""); c != 404 {
		t.Errorf("other user read private = %d", c)
	}
	if c := read(nil, ""); c != 404 {
		t.Errorf("anonymous read private = %d", c)
	}
	if c := read(ad, ""); c != 404 {
		t.Errorf("admin read private = %d", c)
	}
	if c, _ := u2.do("POST", "/api/address", `{"name":"secret.box"}`); c != 409 {
		t.Errorf("other user took a private address: %d", c)
	}
	u1.do("PATCH", "/api/me/addresses/"+url.PathEscape(addr), `{"private":false}`)
	if c := read(nil, ""); c != 200 {
		t.Errorf("public again = %d", c)
	}

	_, set := ad.do("GET", "/admin/api/settings", "")
	set["keys_per_user"] = 1
	ad.do("PUT", "/admin/api/settings", mustJSON(set))
	if c, _ := u1.do("POST", "/api/me/keys", `{"name":"two"}`); c != 403 {
		t.Errorf("over key limit = %d", c)
	}
}

func TestPrivateAddressByKey(t *testing.T) {
	_, web, _ := testSetup(t)
	u := newAdmin(t, web.URL)
	u.do("POST", "/api/auth/signup", `{"email":"ci@example.com","password":"correct-horse-7"}`)
	_, out := u.do("POST", "/api/me/keys", `{"name":"CI"}`)
	key, _ := out["secret"].(string)
	call := func(method, path, body, k string) (int, map[string]any) {
		req, _ := http.NewRequest(method, web.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		return r.StatusCode, m
	}
	if c, _ := call("POST", "/api/address", `{"name":"anon-private","private":true}`, ""); c != 401 {
		t.Errorf("anonymous private = %d, want 401", c)
	}
	c, res := call("POST", "/api/address", `{"name":"ci-box","private":true}`, key)
	if c != 200 || res["private"] != true {
		t.Fatalf("private by key = %d %v", c, res)
	}
	addr := res["address"].(string)
	if c, _ := call("GET", "/api/inbox/"+url.PathEscape(addr), "", ""); c != 404 {
		t.Errorf("anonymous read of private = %d", c)
	}
	if c, _ := call("GET", "/api/inbox/"+url.PathEscape(addr), "", key); c != 200 {
		t.Errorf("owner key read = %d", c)
	}
	if c, h := call("GET", "/api/me/addresses", "", key); c != 200 || len(h["addresses"].([]any)) != 1 {
		t.Errorf("history by key = %d %v", c, h)
	}
	if c, _ := call("PATCH", "/api/me/addresses/"+url.PathEscape(addr), `{"private":false}`, key); c != 200 {
		t.Errorf("make public by key = %d", c)
	}
	if c, _ := call("GET", "/api/inbox/"+url.PathEscape(addr), "", ""); c != 200 {
		t.Errorf("public again = %d", c)
	}
	if c, _ := call("GET", "/api/me/keys", "", key); c != 401 {
		t.Errorf("key listing keys = %d, want 401", c)
	}
	_, cfg := call("GET", "/api/config", "", "")
	lim, _ := cfg["limits"].(map[string]any)
	if lim == nil || lim["anonymous"] == nil || lim["account"] == nil || lim["api_key"] == nil {
		t.Errorf("config limits = %v", cfg["limits"])
	}
}
