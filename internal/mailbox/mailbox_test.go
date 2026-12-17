package mailbox

import (
	"encoding/base64"
	"testing"
)

func TestParseAccountLine(t *testing.T) {
	cases := []struct {
		line, email, kind, auth string
		cid, csec, secret       string
		host                    string
		wantErr                 bool
	}{
		{
			line: "me@gmail.com 111-abc.apps.googleusercontent.com GOCSPX-sekret 1//04refreshtokenvalue",
			email: "me@gmail.com", kind: "gmail", auth: "oauth", cid: "111-abc.apps.googleusercontent.com", csec: "GOCSPX-sekret", secret: "1//04refreshtokenvalue", host: "imap.gmail.com",
		},
		{
			line: "user@outlook.com\td26d9b57-51c0-4ad4-933e-23e18d6d55b1\tM.C5_longrefreshtokenvaluethatisquitelong0123456789abcdef",
			email: "user@outlook.com", kind: "outlook", auth: "oauth", cid: "d26d9b57-51c0-4ad4-933e-23e18d6d55b1", secret: "M.C5_longrefreshtokenvaluethatisquitelong0123456789abcdef", host: "outlook.office365.com",
		},
		{
			line: "me@gmail.com|abcdefghijklmnop", email: "me@gmail.com", kind: "gmail", auth: "password", secret: "abcdefghijklmnop", host: "imap.gmail.com",
		},
		{
			line: "me@zoho.com : imap.zoho.com : abcdefghijklmnop", email: "me@zoho.com", kind: "imap", auth: "password", secret: "abcdefghijklmnop", host: "imap.zoho.com",
		},
		{
			line: "you@gmail.com|111-abc.apps.googleusercontent.com|GOCSPX-secret|1//04refreshtoken",
			email: "you@gmail.com", kind: "gmail", auth: "oauth", cid: "111-abc.apps.googleusercontent.com", csec: "GOCSPX-secret", secret: "1//04refreshtoken", host: "imap.gmail.com",
		},
		{
			line: "you@outlook.com|d26d9b57-51c0-4ad4-933e-23e18d6d55b1|M.C5_refreshtoken0123456789",
			email: "you@outlook.com", kind: "outlook", auth: "oauth", cid: "d26d9b57-51c0-4ad4-933e-23e18d6d55b1", secret: "M.C5_refreshtoken0123456789", host: "outlook.office365.com",
		},
		{
			line: "you@gmail.com:abcdefghijklmnop",
			email: "you@gmail.com", kind: "gmail", auth: "password", secret: "abcdefghijklmnop", host: "imap.gmail.com",
		},
		{
			line: "you@gmail.com:abcd efgh ijkl mnop",
			email: "you@gmail.com", kind: "gmail", auth: "password", secret: "abcdefghijklmnop", host: "imap.gmail.com",
		},
		{
			line: "you@example.com|My.Secret!123|imap.example.com:993",
			email: "you@example.com", kind: "imap", auth: "password", secret: "My.Secret!123", host: "imap.example.com",
		},
		{
			line: "mzp_tok_abc12345",
			email: "", kind: "mzpanel", auth: "token", secret: "mzp_tok_abc12345", host: DefaultMZPanelBaseURL,
		},
		{
			line: "mzp_tok_abc12345|https://panel.example.com/",
			email: "", kind: "mzpanel", auth: "token", secret: "mzp_tok_abc12345", host: "https://panel.example.com",
		},
		{line: "mzp_tok_abc12345|http://panel.example.com", wantErr: true},
		{line: "mzp_", wantErr: true},
		{line: "broken-line-no-email abcdefghijklmnop", wantErr: true},
		{line: "me@gmail.com 111.apps.googleusercontent.com GOCSPX-only-no-refresh", wantErr: true},
	}
	for _, c := range cases {
		pl := ParseAccountLine(c.line)
		if c.wantErr {
			if pl.Err == "" {
				t.Errorf("%q: expected error, got %+v", c.line, pl.Mailbox)
			}
			continue
		}
		if pl.Err != "" {
			t.Errorf("%q: %s", c.line, pl.Err)
			continue
		}
		m := pl.Mailbox
		if m.Email != c.email || m.Kind != c.kind || m.Auth != c.auth || m.ClientID != c.cid || m.ClientSecret != c.csec || m.Secret != c.secret || m.Host != c.host {
			t.Errorf("%q ->\n got  kind=%s auth=%s cid=%s csec=%s secret=%s host=%s\n want kind=%s auth=%s cid=%s csec=%s secret=%s host=%s",
				c.line, m.Kind, m.Auth, m.ClientID, m.ClientSecret, m.Secret, m.Host, c.kind, c.auth, c.cid, c.csec, c.secret, c.host)
		}
	}
}

func TestCanonicalAndRecipient(t *testing.T) {
	for in, want := range map[string]string{
		"J.O.H.N+shop@Gmail.com":   "john@gmail.com",
		"john@googlemail.com":      "john@gmail.com",
		"first.last+x@outlook.com": "first.last@outlook.com",
		"a.b@company.com":          "a.b@company.com",
	} {
		if got := Canonical(in); got != want {
			t.Errorf("Canonical(%q) = %q, want %q", in, got, want)
		}
	}
	raw := []byte("From: a@x.test\r\nTo: Someone <other@x.test>, J.ohn+t1@gmail.com\r\nSubject: s\r\n\r\nbody")
	if got := RecipientOf(raw, "john@gmail.com"); got != "j.ohn+t1@gmail.com" {
		t.Errorf("RecipientOf = %q", got)
	}
	if got := RecipientOf([]byte("To: list@x.test\r\n\r\nb"), "John@gmail.com"); got != "john@gmail.com" {
		t.Errorf("bcc recipient = %q", got)
	}
}

func TestIDTokenEmail(t *testing.T) {
	tok := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"preferred_username":"Me@Outlook.com"}`)) + ".y"
	if got := idTokenEmail(tok); got != "me@outlook.com" {
		t.Errorf("id token email = %q", got)
	}
}
