// Package notify evaluates per-user notification & keyword watchlist rules and
// delivers outbound alerts to Telegram, Discord, Slack, or custom Webhooks.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/store"
)

// Event describes a newly received message ready for notification matching.
type Event struct {
	OwnerID      int64
	MailboxID    int64 // 0 for temp/private inbound addresses
	MailboxEmail string
	MailboxLabel string
	Group        string
	Tags         []string
	Address      string
	MessageID    string
	From         string
	Subject      string
	Snippet      string
	Code         string
	Link         string
	ReceivedAt   int64
	Brand        string
}

// TelegramAPIBase is overridable in tests.
var TelegramAPIBase = "https://api.telegram.org"

// AllowLoopback may be toggled true in unit tests to permit httptest servers.
var AllowLoopback = false

// Dispatcher processes notification events asynchronously in a small worker pool.
type Dispatcher struct {
	store  *store.Store
	client *http.Client
	ch     chan Event
}

// NewDispatcher creates a Dispatcher and starts its background workers.
func NewDispatcher(ctx context.Context, st *store.Store) *Dispatcher {
	d := &Dispatcher{
		store:  st,
		client: newSafeHTTPClient(),
		ch:     make(chan Event, 256),
	}
	for i := 0; i < 4; i++ {
		go d.worker(ctx)
	}
	return d
}

// Dispatch queues ev without blocking message delivery. Old backfilled messages
// (>10 minutes old) are skipped so initial IMAP/MZPanel sync does not flood.
func (d *Dispatcher) Dispatch(ev Event) {
	if d == nil || ev.OwnerID == 0 {
		return
	}
	if ev.ReceivedAt > 0 && time.Now().Unix()-ev.ReceivedAt > 600 {
		return
	}
	select {
	case d.ch <- ev:
	default:
		slog.Warn("notify queue full, dropping event", "owner", ev.OwnerID, "addr", ev.Address)
	}
}

func (d *Dispatcher) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-d.ch:
			d.handle(ctx, ev)
		}
	}
}

func (d *Dispatcher) handle(ctx context.Context, ev Event) {
	rules, err := d.store.ActiveNotifyRulesOf(ctx, ev.OwnerID)
	if err != nil || len(rules) == 0 {
		return
	}
	for _, rule := range rules {
		ok, hits := Matches(rule, ev)
		if !ok {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := d.Send(cctx, rule, ev, hits)
		cancel()
		if err != nil {
			slog.Warn("notify send failed", "rule", rule.ID, "kind", rule.Kind, "err", err)
			d.store.RecordNotifyResult(context.WithoutCancel(ctx), rule.ID, err.Error())
		} else {
			d.store.RecordNotifyResult(context.WithoutCancel(ctx), rule.ID, "")
		}
	}
}

// Matches reports whether ev satisfies rule's scope, sender, and trigger filters,
// returning any matched watchlist keywords.
func Matches(rule store.NotifyRule, ev Event) (bool, []string) {
	switch rule.ScopeType {
	case "", "all":
	case "addresses":
		if ev.MailboxID != 0 {
			return false, nil
		}
	case "mailbox":
		id, _ := strconv.ParseInt(rule.ScopeValue, 10, 64)
		if id == 0 || ev.MailboxID != id {
			return false, nil
		}
	case "group":
		if ev.MailboxID == 0 || !strings.EqualFold(ev.Group, rule.ScopeValue) {
			return false, nil
		}
	case "tag":
		if ev.MailboxID == 0 {
			return false, nil
		}
		want := strings.ToLower(strings.TrimPrefix(rule.ScopeValue, "#"))
		found := false
		for _, tg := range ev.Tags {
			if strings.EqualFold(tg, want) {
				found = true
				break
			}
		}
		if !found {
			return false, nil
		}
	default:
		return false, nil
	}

	if sf := strings.TrimSpace(rule.SenderFilter); sf != "" {
		fromL := strings.ToLower(ev.From)
		ok := false
		for _, part := range strings.Split(sf, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p != "" && strings.Contains(fromL, p) {
				ok = true
				break
			}
		}
		if !ok {
			return false, nil
		}
	}

	hasCode := ev.Code != "" || ev.Link != ""
	var hits []string
	if len(rule.Keywords) > 0 {
		hay := strings.ToLower(ev.Subject + "\n" + ev.Snippet + "\n" + ev.From)
		for _, kw := range rule.Keywords {
			if kw != "" && strings.Contains(hay, kw) {
				hits = append(hits, kw)
			}
		}
	}
	switch rule.Trigger {
	case "all":
		return true, hits
	case "codes":
		return hasCode, hits
	case "keywords":
		return len(hits) > 0, hits
	case "", "codes_or_keywords":
		return hasCode || len(hits) > 0, hits
	default:
		return false, nil
	}
}

// ValidateTarget validates a rule's kind and target string before persistence.
func ValidateTarget(kind, target string) error {
	target = strings.TrimSpace(target)
	switch kind {
	case "telegram":
		var tg struct {
			BotToken string `json:"bot_token"`
			ChatID   string `json:"chat_id"`
		}
		if err := json.Unmarshal([]byte(target), &tg); err != nil {
			return errors.New("telegram target must include bot_token and chat_id")
		}
		if strings.TrimSpace(tg.BotToken) == "" || strings.TrimSpace(tg.ChatID) == "" {
			return errors.New("telegram bot_token and chat_id are required")
		}
		if !strings.Contains(tg.BotToken, ":") || strings.ContainsAny(tg.BotToken, " /\r\n") {
			return errors.New("invalid Telegram bot token format")
		}
		return nil
	case "discord", "slack", "webhook":
		u, err := url.Parse(target)
		if err != nil || u.Host == "" {
			return errors.New("enter a valid webhook URL")
		}
		if u.Scheme != "https" && !(AllowLoopback && u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
			return errors.New("webhook URL must use HTTPS")
		}
		h := strings.ToLower(u.Hostname())
		if !AllowLoopback {
			if kind == "discord" && h != "discord.com" && h != "discordapp.com" && !strings.HasSuffix(h, ".discord.com") {
				return errors.New("Discord webhook URL must be on discord.com")
			}
			if kind == "slack" && h != "hooks.slack.com" {
				return errors.New("Slack webhook URL must be on hooks.slack.com")
			}
		}
		if !AllowLoopback && isDisallowedHost(h) {
			return errors.New("private or local webhook hosts are not allowed")
		}
		return nil
	default:
		return errors.New("unsupported notification channel")
	}
}

// Send delivers a single formatted notification for rule and ev.
func (d *Dispatcher) Send(ctx context.Context, rule store.NotifyRule, ev Event, hits []string) error {
	if ev.Brand == "" {
		ev.Brand = "MZInbox"
	}
	var endpoint string
	var body []byte
	var err error
	headers := map[string]string{"Content-Type": "application/json", "User-Agent": "MZInbox-Notify/1.0"}

	switch rule.Kind {
	case "telegram":
		var tg struct {
			BotToken string `json:"bot_token"`
			ChatID   string `json:"chat_id"`
		}
		if err := json.Unmarshal([]byte(rule.Target), &tg); err != nil {
			return errors.New("invalid Telegram credentials")
		}
		endpoint = strings.TrimRight(TelegramAPIBase, "/") + "/bot" + strings.TrimSpace(tg.BotToken) + "/sendMessage"
		body, err = buildTelegramPayload(strings.TrimSpace(tg.ChatID), ev, hits)
	case "discord":
		endpoint = rule.Target
		body, err = buildDiscordPayload(ev, hits)
	case "slack":
		endpoint = rule.Target
		body, err = buildSlackPayload(ev, hits)
	case "webhook":
		endpoint = rule.Target
		body, err = buildWebhookPayload(ev, hits)
		if rule.Secret != "" {
			mac := hmac.New(sha256.New, []byte(rule.Secret))
			mac.Write(body)
			headers["X-MZInbox-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		headers["X-MZInbox-Event"] = "message.received"
	default:
		return errors.New("unsupported channel")
	}
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func buildTelegramPayload(chatID string, ev Event, hits []string) ([]byte, error) {
	var b strings.Builder
	if len(hits) > 0 {
		fmt.Fprintf(&b, "🚨 <b>ALERT [%s]</b>", html.EscapeString(strings.Join(hits, ", ")))
	} else if ev.Code != "" {
		fmt.Fprintf(&b, "🔐 <b>OTP Code · %s</b>", html.EscapeString(ev.Brand))
	} else {
		fmt.Fprintf(&b, "📩 <b>New Mail · %s</b>", html.EscapeString(ev.Brand))
	}
	if ev.Group != "" {
		fmt.Fprintf(&b, " · <i>%s</i>", html.EscapeString(ev.Group))
	}
	b.WriteString("\n")
	if ev.Code != "" {
		fmt.Fprintf(&b, "Code: <code>%s</code>\n", html.EscapeString(ev.Code))
	}
	fmt.Fprintf(&b, "<b>To:</b> %s\n", html.EscapeString(ev.Address))
	fmt.Fprintf(&b, "<b>From:</b> %s\n", html.EscapeString(ev.From))
	if ev.Subject != "" {
		fmt.Fprintf(&b, "<b>Subject:</b> %s\n", html.EscapeString(ev.Subject))
	}
	if ev.Snippet != "" {
		snip := ev.Snippet
		if len(snip) > 180 {
			snip = snip[:180] + "…"
		}
		fmt.Fprintf(&b, "\n%s", html.EscapeString(snip))
	}
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     b.String(),
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if ev.Link != "" {
		payload["reply_markup"] = map[string]any{
			"inline_keyboard": [][]map[string]string{{{"text": "Open verification link", "url": ev.Link}}},
		}
	}
	return json.Marshal(payload)
}

func buildDiscordPayload(ev Event, hits []string) ([]byte, error) {
	color := 0x34e39b // MZInbox accent green
	title := "New Mail"
	if len(hits) > 0 {
		color = 0xef4444
		title = "ALERT: " + strings.Join(hits, ", ")
	} else if ev.Code != "" {
		title = "OTP Code: " + ev.Code
	}
	fields := []map[string]any{
		{"name": "To", "value": ev.Address, "inline": true},
		{"name": "From", "value": nonEmpty(ev.From, "(unknown)"), "inline": true},
	}
	if ev.Group != "" {
		fields = append(fields, map[string]any{"name": "Group", "value": ev.Group, "inline": true})
	}
	if ev.Code != "" {
		fields = append(fields, map[string]any{"name": "Code", "value": "`" + ev.Code + "`", "inline": true})
	}
	if ev.Link != "" {
		fields = append(fields, map[string]any{"name": "Link", "value": ev.Link, "inline": false})
	}
	desc := ev.Subject
	if ev.Snippet != "" {
		if desc != "" {
			desc += "\n"
		}
		desc += ev.Snippet
	}
	if len(desc) > 300 {
		desc = desc[:300] + "…"
	}
	return json.Marshal(map[string]any{
		"embeds": []map[string]any{{
			"title":       title,
			"description": desc,
			"color":       color,
			"fields":      fields,
			"footer":      map[string]string{"text": ev.Brand},
		}},
	})
}

func buildSlackPayload(ev Event, hits []string) ([]byte, error) {
	head := "📩 *New Mail*"
	if len(hits) > 0 {
		head = fmt.Sprintf("🚨 *ALERT [%s]*", strings.Join(hits, ", "))
	} else if ev.Code != "" {
		head = fmt.Sprintf("🔐 *OTP Code:* `%s`", ev.Code)
	}
	lines := []string{head, fmt.Sprintf("*To:* %s  |  *From:* %s", ev.Address, ev.From)}
	if ev.Subject != "" {
		lines = append(lines, "*Subject:* "+ev.Subject)
	}
	if ev.Link != "" {
		lines = append(lines, fmt.Sprintf("<%s|Open verification link>", ev.Link))
	}
	return json.Marshal(map[string]any{"text": strings.Join(lines, "\n")})
}

func buildWebhookPayload(ev Event, hits []string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"event":            "message.received",
		"message_id":       ev.MessageID,
		"address":          ev.Address,
		"mailbox_id":       ev.MailboxID,
		"mailbox_email":    ev.MailboxEmail,
		"group":            ev.Group,
		"tags":             ev.Tags,
		"from":             ev.From,
		"subject":          ev.Subject,
		"snippet":          ev.Snippet,
		"code":             ev.Code,
		"link":             ev.Link,
		"matched_keywords": hits,
		"received_at":      ev.ReceivedAt,
	})
}

func nonEmpty(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func newSafeHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if !AllowLoopback && !isPublicIP(ip) {
					return nil, errors.New("blocked non-public webhook destination")
				}
			}
			if len(ips) == 0 {
				return nil, errors.New("no IP resolved for webhook host")
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func isDisallowedHost(h string) bool {
	if isLoopbackHost(h) || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return !isPublicIP(ip)
	}
	return false
}

func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}
