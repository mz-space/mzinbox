package mail

import (
	"strings"
	"testing"
)

func defaultTestRules() NameRules {
	return NameRules{
		NameMin: 3, NameMax: 32, RandomStyle: "human", RandomLen: 10,
		Forbidden: []string{"admin", "administrator", "postmaster", "hostmaster", "webmaster", "abuse", "root", "security",
			"support", "info", "noreply", "no-reply", "mailer-daemon", "billing", "sales"},
	}
}

func TestExtract(t *testing.T) {
	cases := []struct{ subj, text, want string }{
		{"Your verification code", "Use 482913 to sign in. © 2026", "482913"},
		{"Welcome", "Your one-time code is 123 456 and expires soon", "123456"},
		{"Verification code", "Code: 7712", "7712"},
		{"Hello", "We shipped in 2026 a new thing, order 99881234", ""},
		{"Sign in", "Your code: AB12CD", "AB12CD"},
	}
	for _, c := range cases {
		if got := ExtractCode(c.subj, c.text, ""); got != c.want {
			t.Errorf("ExtractCode(%q, %q) = %q, want %q", c.subj, c.text, got, c.want)
		}
	}
	link := ExtractLink("", `<a href="https://x.example/unsubscribe">u</a> <a href="https://x.example/auth/confirm?token=a&amp;b=1">Confirm</a>`)
	if link != "https://x.example/auth/confirm?token=a&b=1" {
		t.Errorf("link = %q", link)
	}
	if got := ExtractLink("see https://x.example/blog/post", ""); got != "" {
		t.Errorf("plain link should not count: %q", got)
	}
}

func TestNames(t *testing.T) {
	r := defaultTestRules()
	for i := 0; i < 50; i++ {
		r.RandomStyle = "word"
		if n := RandomName(r); len(n) != 10 || CheckName(n, r) != nil {
			t.Fatalf("word name %q", n)
		}
	}
	if CheckName("post.master", r) != ErrNameReserved || CheckName("ab", r) != ErrNameLength || CheckName("a..b", r) != ErrNameChars {
		t.Error("name rules")
	}
	if n, d := SplitAddress(" Bob@Mail.Example.TEST "); n != "bob" || d != "mail.example.test" {
		t.Errorf("split = %s %s", n, d)
	}
}

func TestHumanNamesAndBlocklist(t *testing.T) {
	r := defaultTestRules()
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		n := RandomName(r)
		if CheckName(n, r) != nil || len(n) < 5 {
			t.Fatalf("bad human name %q", n)
		}
		seen[n] = true
	}
	if len(seen) < 1990 {
		t.Errorf("only %d distinct names in 2000 draws", len(seen))
	}
	blocked := []string{"admin", "Admin123", "a.d.m.i.n", "4dm1n", "postmaster", "paypal-support", "p4ypal.help", "vietcombank.vn",
		"secure-binance", "congan.hanoi", "fbi", "fbi007", "fuckyou", "ditme123", "vcl", "dm", "support", "no-reply", "bidv"}
	for _, n := range blocked {
		if JudgeName(strings.ToLower(n), r).OK {
			t.Errorf("%q should be blocked", n)
		}
	}
	allowed := []string{"linh.tran92", "torpedo", "therapist", "anna_wells", "classic", "grapefruit", "fukuoka", "nguyen.van.a", "bankai"}
	for _, n := range allowed {
		if v := JudgeName(n, r); !v.OK {
			t.Errorf("%q should be allowed, got %+v", n, v)
		}
	}
	r.Forbidden = []string{"*bank*", "vip"}
	if JudgeName("mybank88", r).OK || JudgeName("v.i.p", r).OK || !JudgeName("vipin", r).OK {
		t.Error("admin wildcards")
	}
	r.BuiltinOff = true
	if !JudgeName("paypal", r).OK {
		t.Error("built-in list should be off")
	}
}
