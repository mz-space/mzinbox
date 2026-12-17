// Package mail handles pure email content operations: RFC 5322 MIME parsing,
// OTP/verification link extraction, address name generation, and sensitive-name
// blocklist validation.
package mail

import (
	"bytes"
	"html"
	"io"
	"mime"
	"regexp"
	"strings"

	_ "github.com/emersion/go-message/charset"
	gomail "github.com/emersion/go-message/mail"

	"mzinbox/internal/store"
)

const bodyMax = 2 << 20 // max bytes kept per displayed body part

var (
	tagRe   = regexp.MustCompile(`(?s)<(script|style|head)[^>]*>.*?</(script|style|head)>|<[^>]+>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

// ParseMessage parses a raw RFC 5322 email into a store.Message. It never
// fails hard: unreadable messages are stored raw with whatever headers exist.
func ParseMessage(raw []byte) *store.Message {
	m := &store.Message{Raw: raw}
	r, err := gomail.CreateReader(bytes.NewReader(raw))
	if err != nil && r == nil {
		m.Subject = "(unreadable message)"
		return m
	}
	h := r.Header
	if s, err := h.Subject(); err == nil {
		m.Subject = s
	}
	if list, err := h.AddressList("From"); err == nil && len(list) > 0 {
		if list[0].Name != "" {
			m.From = list[0].Name + " <" + list[0].Address + ">"
		} else {
			m.From = list[0].Address
		}
	} else {
		m.From = h.Get("From")
	}
	if d, err := h.Date(); err == nil {
		m.Date = d.UTC().Format("2006-01-02T15:04:05Z")
	}
	for {
		p, err := r.NextPart()
		if err == io.EOF || (err != nil && p == nil) {
			break
		}
		switch ph := p.Header.(type) {
		case *gomail.InlineHeader:
			ct, _, _ := ph.ContentType()
			b, _ := io.ReadAll(io.LimitReader(p.Body, bodyMax))
			switch {
			case ct == "text/html" && m.HTML == "":
				m.HTML = string(b)
			case (ct == "text/plain" || ct == "") && m.Text == "":
				m.Text = string(b)
			default:
				name := ""
				if _, params, err := ph.ContentDisposition(); err == nil {
					name = params["filename"]
				}
				if name == "" {
					_, params, _ := mime.ParseMediaType(ph.Get("Content-Type"))
					name = params["name"]
				}
				if name != "" {
					m.Files = append(m.Files, store.Attachment{Name: name, Type: ct, Size: len(b)})
					m.AttachBytes = append(m.AttachBytes, b)
				}
			}
		case *gomail.AttachmentHeader:
			name, _ := ph.Filename()
			ct, _, _ := ph.ContentType()
			b, _ := io.ReadAll(io.LimitReader(p.Body, 25<<20))
			if name == "" {
				name = "attachment"
			}
			m.Files = append(m.Files, store.Attachment{Name: name, Type: ct, Size: len(b)})
			m.AttachBytes = append(m.AttachBytes, b)
		}
	}
	src := m.Text
	if strings.TrimSpace(src) == "" {
		src = html.UnescapeString(tagRe.ReplaceAllString(m.HTML, " "))
	}
	m.Snippet = strings.TrimSpace(spaceRe.ReplaceAllString(src, " "))
	if r := []rune(m.Snippet); len(r) > 160 {
		m.Snippet = string(r[:160]) + "…"
	}
	m.Code = ExtractCode(m.Subject, m.Text, m.HTML)
	m.Link = ExtractLink(m.Text, m.HTML)
	return m
}

// AttachmentData re-parses the raw message and returns attachment n.
func AttachmentData(raw []byte, n int) (store.Attachment, []byte, bool) {
	m := ParseMessage(raw)
	if n < 0 || n >= len(m.Files) {
		return store.Attachment{}, nil, false
	}
	return m.Files[n], m.AttachBytes[n], true
}

// HeaderAddress extracts "user@host" from a header value such as "Name <user@host>".
func HeaderAddress(from string) string {
	if i := strings.LastIndexByte(from, '<'); i >= 0 {
		if j := strings.IndexByte(from[i:], '>'); j > 0 {
			return strings.ToLower(from[i+1 : i+j])
		}
	}
	if strings.Contains(from, "@") && !strings.ContainsAny(from, " <>") {
		return strings.ToLower(from)
	}
	return ""
}
