// Package mailout sends optional outbound emails used exclusively for
// password-reset links. Supported providers:
//   - smtp:       any SMTP server (STARTTLS, implicit TLS, or plain)
//   - resend:     Resend API
//   - cloudflare: Cloudflare Email Sending
package mailout

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Config holds outbound mail provider settings.
type Config struct {
	Provider  string `json:"provider"` // "" (off) | smtp | resend | cloudflare
	From      string `json:"from"`     // "Name <noreply@example.com>"
	SMTPHost  string `json:"smtp_host"`
	SMTPPort  int    `json:"smtp_port"`
	SMTPUser  string `json:"smtp_user"`
	SMTPTLS   string `json:"smtp_tls"` // starttls | tls | none
	CFAccount string `json:"cf_account"`
	// Secrets (never returned to browsers).
	SMTPPass  string `json:"smtp_pass,omitempty"`
	ResendKey string `json:"resend_key,omitempty"`
	CFToken   string `json:"cf_token,omitempty"`
}

// Provider API endpoints (exported as variables for tests).
var (
	ResendURL    = "https://api.resend.com/emails"
	CFSendingURL = func(account string) string {
		return "https://api.cloudflare.com/client/v4/accounts/" + account + "/email/sending/send"
	}
)

// View returns a browser-safe representation omitting all secrets.
func (m Config) View() map[string]any {
	return map[string]any{
		"provider":       m.Provider,
		"from":           m.From,
		"smtp_host":      m.SMTPHost,
		"smtp_port":      m.SMTPPort,
		"smtp_user":      m.SMTPUser,
		"smtp_tls":       m.SMTPTLS,
		"cf_account":     m.CFAccount,
		"has_smtp_pass":  m.SMTPPass != "",
		"has_resend_key": m.ResendKey != "",
		"has_cf_token":   m.CFToken != "",
	}
}

// Ready reports whether mail can be sent with this configuration.
func (m Config) Ready() bool {
	if m.From == "" {
		return false
	}
	switch m.Provider {
	case "smtp":
		return m.SMTPHost != ""
	case "resend":
		return m.ResendKey != ""
	case "cloudflare":
		return m.CFAccount != "" && m.CFToken != ""
	}
	return false
}

// Send delivers one plain-text message.
func (m Config) Send(ctx context.Context, to, subject, text string) error {
	if !m.Ready() {
		return errors.New("outbound mail isn't set up")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch m.Provider {
	case "smtp":
		return m.sendSMTP(ctx, to, subject, text)
	case "resend":
		return postJSON(ctx, ResendURL, m.ResendKey, map[string]any{
			"from": m.From, "to": []string{to}, "subject": subject, "text": text,
		}, nil)
	case "cloudflare":
		from := map[string]string{"address": m.From}
		if a, err := mail.ParseAddress(m.From); err == nil {
			from = map[string]string{"address": a.Address, "name": a.Name}
		}
		var out struct {
			Success bool `json:"success"`
			Errors  []struct {
				Message string `json:"message"`
			} `json:"errors"`
			Result struct {
				PermanentBounces     []string `json:"permanent_bounces"`
				SuppressedRecipients []string `json:"suppressed_recipients"`
			} `json:"result"`
		}
		if err := postJSON(ctx, CFSendingURL(m.CFAccount), m.CFToken,
			map[string]any{"from": from, "to": []string{to}, "subject": subject, "text": text}, &out); err != nil {
			return err
		}
		// HTTP 200 can still mean Cloudflare did not deliver the message.
		if len(out.Result.PermanentBounces) > 0 || len(out.Result.SuppressedRecipients) > 0 {
			return errors.New("Cloudflare didn't deliver: the recipient bounced or is suppressed")
		}
		return nil
	}
	return errors.New("unknown provider")
}

func postJSON(ctx context.Context, url, token string, body any, out any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("can't reach the mail provider: %w", err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
			Errors  []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Message
		if msg == "" && len(e.Errors) > 0 {
			msg = e.Errors[0].Message
		}
		if msg == "" {
			msg = "HTTP " + strconv.Itoa(res.StatusCode)
		}
		return errors.New("the mail provider refused: " + msg)
	}
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	return nil
}

func (m Config) sendSMTP(ctx context.Context, to, subject, text string) error {
	port := m.SMTPPort
	if port == 0 {
		port = map[string]int{"tls": 465, "none": 25}[m.SMTPTLS]
		if port == 0 {
			port = 587
		}
	}
	addr := net.JoinHostPort(m.SMTPHost, strconv.Itoa(port))
	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if m.SMTPTLS == "tls" {
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: m.SMTPHost})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("can't reach %s: %w", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, m.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if m.SMTPTLS == "" || m.SMTPTLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the server doesn't offer STARTTLS (choose TLS or none)")
		}
		if err := c.StartTLS(&tls.Config{ServerName: m.SMTPHost}); err != nil {
			return err
		}
	}
	if m.SMTPUser != "" {
		if err := c.Auth(smtp.PlainAuth("", m.SMTPUser, m.SMTPPass, m.SMTPHost)); err != nil {
			return fmt.Errorf("sign-in refused: %w", err)
		}
	}
	from := m.From
	if a, err := mail.ParseAddress(m.From); err == nil {
		from = a.Address
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	host := "mzinbox"
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		host = from[i+1:]
	}
	msg := "From: " + m.From + "\r\nTo: " + to + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", subject) +
		"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMessage-ID: <" + randHex(12) + "@" + host + ">" +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		strings.ReplaceAll(text, "\n", "\r\n")
	if _, err := io.WriteString(w, msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
