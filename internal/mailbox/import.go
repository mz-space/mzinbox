// Package mailbox manages connected Gmail, Outlook, and generic IMAP accounts:
// bulk line parsing, Microsoft/Google OAuth2 token flows, and read-only IMAP
// IDLE synchronization.
package mailbox

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"mzinbox/internal/store"
)

var (
	reGUID      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	reHost      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	reAppPass   = regexp.MustCompile(`^[a-z]{16}$`)
	reAppChunk  = regexp.MustCompile(`^[a-z]{4}$`)
	reField     = regexp.MustCompile(`[\s|,;:]+`)
	reMZPField  = regexp.MustCompile(`[\s|,;]+`)
)

// ParsedLine is the result of parsing one bulk-import line.
type ParsedLine struct {
	store.Mailbox
	Err string
}

// ProviderOf returns a stable provider identifier for a parsed or stored
// mailbox ("gmail_oauth", "gmail_app_password", "outlook_oauth", "imap", "mzpanel").
func ProviderOf(m store.Mailbox) string {
	switch m.Kind {
	case "gmail":
		if m.Auth == "oauth" {
			return "gmail_oauth"
		}
		return "gmail_app_password"
	case "outlook":
		return "outlook_oauth"
	case "imap":
		return "imap"
	case "mzpanel":
		return "mzpanel"
	default:
		return m.Kind
	}
}

func splitFields(line string) []string {
	var out []string
	for _, f := range reField.Split(line, -1) {
		f = strings.Trim(strings.TrimSpace(f), `"'`)
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func looksLikeMailHost(h string) bool {
	return strings.HasPrefix(h, "imap.") || strings.HasPrefix(h, "mail.") || strings.HasPrefix(h, "pop.")
}

func parseMZPanelLine(line string) (ParsedLine, bool) {
	if strings.Contains(line, "@") {
		return ParsedLine{}, false
	}
	var fields []string
	for _, f := range reMZPField.Split(line, -1) {
		f = strings.Trim(strings.TrimSpace(f), `"'`)
		if f != "" {
			fields = append(fields, f)
		}
	}
	if len(fields) == 0 {
		return ParsedLine{}, false
	}
	var tok, rawURL string
	var extras []string
	for _, f := range fields {
		low := strings.ToLower(f)
		if low == "mzpanel" {
			continue
		}
		if strings.HasPrefix(low, "mzpanel:") {
			f = strings.TrimSpace(f[len("mzpanel:"):])
			if f == "" {
				continue
			}
		}
		if tok == "" && strings.HasPrefix(f, "mzp_") {
			tok = f
			continue
		}
		extras = append(extras, f)
	}
	if tok == "" {
		return ParsedLine{}, false
	}
	base := store.Mailbox{Kind: "mzpanel", Auth: "token"}
	if len(tok) <= len("mzp_") {
		return ParsedLine{Mailbox: base, Err: "MZPanel API token is incomplete"}, true
	}
	if len(extras) > 1 {
		return ParsedLine{Mailbox: base, Err: "unexpected extra fields on MZPanel line"}, true
	}
	if len(extras) == 1 {
		rawURL = extras[0]
	}
	baseURL, err := ValidateMZPanelBaseURL(rawURL)
	if err != nil {
		return ParsedLine{Mailbox: base, Err: err.Error()}, true
	}
	base.Host = baseURL
	base.Secret = tok
	return ParsedLine{Mailbox: base}, true
}

// ParseAccountLine recognizes each field by shape and builds a Mailbox, or
// returns an error message explaining what is missing.
func ParseAccountLine(line string) ParsedLine {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ParsedLine{Err: "empty"}
	}
	if pl, ok := parseMZPanelLine(trimmed); ok {
		return pl
	}
	fields := splitFields(trimmed)
	if len(fields) == 0 {
		return ParsedLine{Err: "empty"}
	}
	var email, googleCID, msCID, googleSecret, host, hostRaw string
	var port int
	var appPass string
	var rest []string
	for _, f := range fields {
		low := strings.ToLower(f)
		switch {
		case strings.Contains(f, "@") && strings.Contains(f[strings.IndexByte(f, '@'):], "."):
			if email == "" {
				email = low
			}
		case strings.HasSuffix(low, ".apps.googleusercontent.com"):
			googleCID = f
		case reGUID.MatchString(f):
			msCID = strings.ToLower(f)
		case strings.HasPrefix(f, "GOCSPX-"):
			googleSecret = f
		case strings.HasPrefix(f, "1//"):
			rest = append(rest, f)
		case isAllDigits(f):
			if p, err := strconv.Atoi(f); err == nil && p >= 1 && p <= 65535 && port == 0 {
				port = p
			} else {
				rest = append(rest, f)
			}
		case len(f) <= 40 && reHost.MatchString(low) && strings.Contains(low, "."):
			if host == "" {
				host, hostRaw = low, f
			} else if looksLikeMailHost(low) && !looksLikeMailHost(host) {
				rest = append(rest, hostRaw)
				host, hostRaw = low, f
			} else {
				rest = append(rest, f)
			}
		case reAppPass.MatchString(low):
			appPass = low
		default:
			rest = append(rest, f)
		}
	}
	if email == "" {
		return ParsedLine{Err: "no email address on this line"}
	}
	if appPass == "" && googleCID == "" && msCID == "" && len(rest) == 4 {
		allChunks := true
		for _, r := range rest {
			if !reAppChunk.MatchString(strings.ToLower(r)) {
				allChunks = false
				break
			}
		}
		if allChunks {
			appPass = strings.ToLower(rest[0] + rest[1] + rest[2] + rest[3])
			rest = nil
		}
	}
	sort.Slice(rest, func(i, j int) bool { return len(rest[i]) > len(rest[j]) })
	m := store.Mailbox{Email: email, Username: email, Port: port}

	switch {
	case googleCID != "":
		m.Kind, m.Auth = "gmail", "oauth"
		m.Host, m.Port = "imap.gmail.com", 993
		m.ClientID, m.ClientSecret = googleCID, googleSecret
		if len(rest) > 0 {
			m.Secret = rest[0]
		}
		if m.ClientSecret == "" || m.Secret == "" {
			return ParsedLine{Err: "Gmail OAuth needs client_id, client_secret (GOCSPX-…) and a refresh token (1//…)"}
		}
	case msCID != "":
		m.Kind, m.Auth = "outlook", "oauth"
		m.Host, m.Port = "outlook.office365.com", 993
		m.ClientID = msCID
		if len(rest) > 0 {
			m.Secret = rest[0]
		}
		for _, r := range rest[1:] {
			if strings.Contains(r, "~") || (len(r) >= 24 && len(r) <= 64) {
				m.ClientSecret = r
				break
			}
		}
		if m.Secret == "" {
			return ParsedLine{Err: "Outlook OAuth needs a client id (GUID) and a refresh token"}
		}
	case appPass != "":
		m.Secret = appPass
		m.Auth = "password"
		if IsGmail(domainOf(email)) {
			m.Kind, m.Host, m.Port = "gmail", "imap.gmail.com", 993
		} else {
			m.Kind = "imap"
			if host != "" {
				m.Host = host
			}
			if m.Host == "" {
				return ParsedLine{Err: "IMAP needs a server (e.g. imap.example.com) with the app password"}
			}
			if m.Port == 0 {
				m.Port = 993
			}
		}
	case len(rest) > 0 && host != "":
		m.Kind, m.Auth, m.Secret, m.Host = "imap", "password", rest[0], host
		if m.Port == 0 {
			m.Port = 993
		}
	default:
		return ParsedLine{Err: "couldn't find a token or app password for " + email}
	}
	return ParsedLine{Mailbox: m}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func domainOf(email string) string {
	if i := strings.LastIndexByte(email, '@'); i >= 0 {
		return email[i+1:]
	}
	return ""
}
