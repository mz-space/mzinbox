package cloudflare

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutingRollback(t *testing.T) {
	var restored []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := func(res string) { fmt.Fprintf(w, `{"success":true,"errors":[],"result":%s}`, res) }
		switch {
		case r.Method == "GET" && r.URL.Path == "/zones/z1/email/routing":
			ok(`{"enabled":false}`)
		case r.Method == "GET" && r.URL.Path == "/zones/z1/dns_records":
			ok(`[{"id":"r1","name":"ex.test","content":"mx.old.test","priority":5}]`)
		case r.Method == "DELETE":
			ok(`{}`)
		case r.Method == "POST" && r.URL.Path == "/zones/z1/dns_records":
			b, _ := io.ReadAll(r.Body)
			restored = append(restored, string(b))
			ok(`{}`)
		default:
			w.WriteHeader(403)
			fmt.Fprint(w, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`)
		}
	}))
	defer fake.Close()
	c := &Client{token: "t", base: fake.URL, hc: fake.Client()}
	err := c.EnableRouting(t.Context(), Zone{ID: "z1", Name: "ex.test"}, "ex.test")
	if err == nil || len(restored) != 1 || !strings.Contains(restored[0], `"mx.old.test"`) || !strings.Contains(restored[0], `"priority":5`) {
		t.Fatalf("err=%v restored=%v", err, restored)
	}
	restored = nil
	fake2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(403)
		fmt.Fprint(w, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`)
	}))
	defer fake2.Close()
	c.base = fake2.URL
	if err := c.EnableRouting(t.Context(), Zone{ID: "z1", Name: "ex.test"}, "ex.test"); err == nil || !strings.Contains(err.Error(), "Zone Settings") {
		t.Fatalf("permission err = %v", err)
	}
}
