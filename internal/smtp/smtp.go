// Package smtp implements MZInbox's receive-only inbound SMTP server.
// It accepts recipients only for active domains (never relays), enforces
// sender allow/block lists, caps message size and per-IP rate, and supports
// optional STARTTLS.
package smtp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	gosmtp "github.com/emersion/go-smtp"

	"mzinbox/internal/app"
	"mzinbox/internal/mail"
	"mzinbox/internal/store"
)

// HardMaxBytes is the absolute maximum message size read before checking runtime settings.
const HardMaxBytes = 50 << 20

type backend struct{ a *app.App }

func (b *backend) NewSession(c *gosmtp.Conn) (gosmtp.Session, error) {
	b.a.MarkSMTPProbe(c.Hostname())
	ip := ""
	if t, ok := c.Conn().RemoteAddr().(*net.TCPAddr); ok {
		ip = t.IP.String()
	}
	return &session{a: b.a, ip: ip}, nil
}

type session struct {
	a     *app.App
	ip    string
	from  string
	rcpts []string
}

func smtpErr(code int, enh gosmtp.EnhancedCode, msg string) error {
	return &gosmtp.SMTPError{Code: code, EnhancedCode: enh, Message: msg}
}

func (s *session) Mail(from string, _ *gosmtp.MailOptions) error {
	s.from = strings.ToLower(from)
	if s.from != "" && !s.a.SenderAllowed(s.from) {
		s.a.Store.Bump(context.Background(), store.StatRejected, 1)
		return smtpErr(550, gosmtp.EnhancedCode{5, 7, 1}, "Sender not accepted here")
	}
	return nil
}

func (s *session) Rcpt(to string, _ *gosmtp.RcptOptions) error {
	to = strings.ToLower(strings.TrimSpace(to))
	at := strings.LastIndexByte(to, '@')
	if at <= 0 || !s.a.Accepts(to[at+1:]) {
		return smtpErr(550, gosmtp.EnhancedCode{5, 7, 1}, "Relay access denied")
	}
	if !mail.ValidLocal(to[:at]) {
		return smtpErr(550, gosmtp.EnhancedCode{5, 1, 1}, "No such mailbox")
	}
	s.rcpts = append(s.rcpts, to)
	return nil
}

func (s *session) Data(r io.Reader) error {
	set := s.a.S()
	if !s.a.Limit.Allow("smtp:"+s.ip, set.SMTPPerMin, time.Minute) {
		_, _ = io.Copy(io.Discard, r)
		return smtpErr(451, gosmtp.EnhancedCode{4, 7, 1}, "Too many messages, slow down")
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch err := s.a.Deliver(ctx, s.from, s.rcpts, buf.Bytes(), "smtp "+s.ip); {
	case errors.Is(err, app.ErrTooBig):
		return smtpErr(552, gosmtp.EnhancedCode{5, 3, 4}, "Message too big")
	case errors.Is(err, app.ErrSender):
		return smtpErr(550, gosmtp.EnhancedCode{5, 7, 1}, "Sender not accepted here")
	case err != nil:
		return smtpErr(451, gosmtp.EnhancedCode{4, 3, 0}, "Temporary storage failure")
	}
	return nil
}

func (s *session) Reset()        { s.from, s.rcpts = "", nil }
func (s *session) Logout() error { return nil }

// NewServer constructs the configured go-smtp server.
func NewServer(a *app.App) *gosmtp.Server {
	cfg := a.Cfg
	srv := gosmtp.NewServer(&backend{a: a})
	srv.Addr = cfg.SMTPAddr
	srv.Domain = cfg.Hostname
	srv.ReadTimeout = 60 * time.Second
	srv.WriteTimeout = 60 * time.Second
	srv.MaxMessageBytes = HardMaxBytes
	srv.MaxRecipients = 20
	srv.AllowInsecureAuth = false
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		srv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				c, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
				return &c, err
			},
		}
	}
	return srv
}
