package mailbox

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/store"
)

const (
	// DefaultMZPanelBaseURL is the hosted MZPanel API endpoint.
	DefaultMZPanelBaseURL = "https://api.mzpanel.com"
	// DefaultMZPanelPoll is the default INBOX polling interval for MZPanel mailboxes.
	DefaultMZPanelPoll = 60 * time.Second

	mzpanelMaxRawBytes     = 10 << 20 // 10 MiB max RFC822 message size
	mzpanelMaxRawRespBytes = 16 << 20 // ~13.4 MiB base64 + JSON envelope margin
	mzpanelMaxJSONBytes    = 4 << 20  // 4 MiB for list/folder responses
	mzpanelPageSize        = 100
	mzpanelResyncLimit     = 200
	mzpanelMaxSincePages   = 50
	mzpanelMaxRateRetries  = 2
	mzpanelInlineRetryMax  = 30 * time.Second
	mzpanelMaxRetryAfter   = 15 * time.Minute
)

// ErrMZPanelTooBig indicates a raw RFC822 message exceeded the 10 MiB cap.
var ErrMZPanelTooBig = errors.New("message exceeds 10 MiB limit")

// ValidateMZPanelBaseURL normalizes and checks an MZPanel API base URL.
// Empty input defaults to DefaultMZPanelBaseURL. Only HTTPS is permitted unless
// the host is localhost, 127.0.0.1, or ::1.
func ValidateMZPanelBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMZPanelBaseURL, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid MZPanel API URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("MZPanel API URL must not contain credentials, query parameters, or fragments")
	}
	if u.Host == "" {
		return "", errors.New("MZPanel API URL must include a host")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
	case "http":
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return "", errors.New("MZPanel API URL must use HTTPS (HTTP is only allowed for localhost)")
		}
	default:
		return "", errors.New("MZPanel API URL must use HTTPS")
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// RedactToken replaces any occurrence of token in s with [REDACTED].
func RedactToken(s, token string) string {
	if token == "" || s == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[REDACTED]")
}

// FlexString unmarshals a JSON string or number into a Go string.
type FlexString string

// UnmarshalJSON accepts a quoted string or JSON number.
func (f *FlexString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if s[0] == '"' {
		var out string
		if err := json.Unmarshal(b, &out); err != nil {
			return err
		}
		*f = FlexString(out)
		return nil
	}
	*f = FlexString(s)
	return nil
}

// MZPanelServer describes one mail server returned by GET /v1/servers/mail/all.
type MZPanelServer struct {
	ServerID   FlexString           `json:"server_id"`
	ServerName string               `json:"server_name"`
	IsOnline   bool                 `json:"is_online"`
	Domains    []string             `json:"domains"`
	Mailboxes  []MZPanelMailboxInfo `json:"mailboxes"`
	Aliases    []json.RawMessage    `json:"aliases,omitempty"`
}

// MZPanelMailboxInfo describes one mailbox entry on an MZPanel server.
type MZPanelMailboxInfo struct {
	Kind    string `json:"kind"` // "user" | "shared"
	Address string `json:"address"`
	Name    string `json:"name"`
	Status  string `json:"status"`
}

// MZPanelFolder describes one mail folder returned by /folders.
type MZPanelFolder struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Total  int    `json:"total"`
	Unread int    `json:"unread"`
}

// MZPanelMessageSummary describes one message header returned by /messages.
type MZPanelMessageSummary struct {
	UID           uint32 `json:"uid"`
	Subject       string `json:"subject"`
	From          string `json:"from"`
	FromName      string `json:"from_name"`
	To            string `json:"to"`
	Date          string `json:"date"`
	Seen          bool   `json:"seen"`
	Flagged       bool   `json:"flagged"`
	HasAttachment bool   `json:"has_attachment"`
	Snippet       string `json:"snippet"`
	MessageID     string `json:"message_id"`
}

// MZPanelMessagesResp is the payload returned by GET .../messages.
type MZPanelMessagesResp struct {
	Messages    []MZPanelMessageSummary `json:"messages"`
	Total       int                     `json:"total"`
	UIDValidity uint32                  `json:"uid_validity"`
	UIDNext     uint32                  `json:"uid_next"`
}

// MZPanelError represents a non-2xx API error from MZPanel.
type MZPanelError struct {
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *MZPanelError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("MZPanel HTTP %d: %s", e.StatusCode, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("MZPanel HTTP %d (%s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("MZPanel HTTP %d", e.StatusCode)
}

// IsAuthError reports whether the token was rejected (revoked, expired, or missing scope).
func (e *MZPanelError) IsAuthError() bool {
	return e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden
}

// IsRateLimit reports whether the API returned HTTP 429.
func (e *MZPanelError) IsRateLimit() bool {
	return e.StatusCode == http.StatusTooManyRequests
}

// IsOffline reports whether the error indicates the target mail server is offline.
func (e *MZPanelError) IsOffline() bool {
	code := strings.ToLower(e.Code)
	msg := strings.ToLower(e.Message)
	if strings.Contains(code, "offline") || strings.Contains(msg, "offline") {
		return true
	}
	return e.StatusCode == http.StatusServiceUnavailable && (code == "server_unavailable" || code == "node_unavailable")
}

// MZPanelClient talks to the MZPanel mail REST API using a Bearer token.
type MZPanelClient struct {
	baseURL string
	token   string
	http    *http.Client
	sleep   func(context.Context, time.Duration) error
	now     func() time.Time
}

// NewMZPanelClient validates baseURL and constructs an MZPanelClient.
func NewMZPanelClient(baseURL, token string) (*MZPanelClient, error) {
	norm, err := ValidateMZPanelBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("enter the MZPanel API token")
	}
	return &MZPanelClient{
		baseURL: norm,
		token:   token,
		http: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects are not allowed")
			},
		},
		sleep: sleepContext,
		now:   time.Now,
	}, nil
}

// BaseURL returns the normalized base URL of this client.
func (c *MZPanelClient) BaseURL() string { return c.baseURL }

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func parseRetryAfter(hdr string, now time.Time) (time.Duration, bool) {
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(hdr); err == nil {
		if secs < 0 {
			return 0, true
		}
		d := time.Duration(secs) * time.Second
		if d > mzpanelMaxRetryAfter {
			d = mzpanelMaxRetryAfter
		}
		return d, true
	}
	if at, err := http.ParseTime(hdr); err == nil {
		d := at.Sub(now)
		if d < 0 {
			return 0, true
		}
		if d > mzpanelMaxRetryAfter {
			d = mzpanelMaxRetryAfter
		}
		return d, true
	}
	return 0, false
}

func (c *MZPanelClient) redact(s string) string { return RedactToken(s, c.token) }

func (c *MZPanelClient) doJSON(ctx context.Context, path string, query url.Values, maxBytes int64, out any) error {
	endpoint := c.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return errors.New(c.redact(err.Error()))
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")

		res, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("can't reach MZPanel: %s", c.redact(err.Error()))
		}
		body, readErr := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
		_ = res.Body.Close()
		if readErr != nil {
			return fmt.Errorf("reading MZPanel response: %s", c.redact(readErr.Error()))
		}
		if res.StatusCode == http.StatusTooManyRequests {
			wait, ok := parseRetryAfter(res.Header.Get("Retry-After"), c.now())
			if !ok {
				wait = 5 * time.Second
			}
			apiErr := c.parseAPIError(res.StatusCode, body)
			apiErr.RetryAfter = wait
			if attempt < mzpanelMaxRateRetries && wait <= mzpanelInlineRetryMax {
				if err := c.sleep(ctx, wait); err != nil {
					return err
				}
				continue
			}
			return apiErr
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return c.parseAPIError(res.StatusCode, body)
		}
		if int64(len(body)) > maxBytes {
			return ErrMZPanelTooBig
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("invalid MZPanel response: %s", c.redact(err.Error()))
		}
		return nil
	}
}

func (c *MZPanelClient) parseAPIError(status int, body []byte) *MZPanelError {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &env)
	return &MZPanelError{
		StatusCode: status,
		Code:       c.redact(FirstLine(env.Error.Code)),
		Message:    c.redact(FirstLine(env.Error.Message)),
	}
}

// ListAllMail calls GET /v1/servers/mail/all and returns every server and mailbox
// visible to the API token.
func (c *MZPanelClient) ListAllMail(ctx context.Context) ([]MZPanelServer, error) {
	var resp struct {
		Servers []MZPanelServer `json:"servers"`
	}
	if err := c.doJSON(ctx, "/v1/servers/mail/all", nil, mzpanelMaxJSONBytes, &resp); err != nil {
		return nil, err
	}
	if resp.Servers == nil {
		return []MZPanelServer{}, nil
	}
	return resp.Servers, nil
}

// ListFolders calls GET /v1/mail/servers/{serverId}/mailboxes/{address}/folders.
func (c *MZPanelClient) ListFolders(ctx context.Context, serverID, address string) ([]MZPanelFolder, error) {
	path := fmt.Sprintf("/v1/mail/servers/%s/mailboxes/%s/folders", url.PathEscape(serverID), url.PathEscape(address))
	var resp struct {
		Folders []MZPanelFolder `json:"folders"`
	}
	if err := c.doJSON(ctx, path, nil, mzpanelMaxJSONBytes, &resp); err != nil {
		return nil, err
	}
	if resp.Folders == nil {
		return []MZPanelFolder{}, nil
	}
	return resp.Folders, nil
}

// ListMessagesPage fetches one newest-first page of message headers from folder.
func (c *MZPanelClient) ListMessagesPage(ctx context.Context, serverID, address, folder string, pageSize, page int) (MZPanelMessagesResp, error) {
	path := fmt.Sprintf("/v1/mail/servers/%s/mailboxes/%s/messages", url.PathEscape(serverID), url.PathEscape(address))
	q := url.Values{
		"folder":   {folder},
		"pageSize": {strconv.Itoa(pageSize)},
		"page":     {strconv.Itoa(page)},
	}
	var resp MZPanelMessagesResp
	err := c.doJSON(ctx, path, q, mzpanelMaxJSONBytes, &resp)
	return resp, err
}

// ListMessagesSince fetches message headers with UID >= since, oldest first.
func (c *MZPanelClient) ListMessagesSince(ctx context.Context, serverID, address, folder string, since uint32) (MZPanelMessagesResp, error) {
	path := fmt.Sprintf("/v1/mail/servers/%s/mailboxes/%s/messages", url.PathEscape(serverID), url.PathEscape(address))
	q := url.Values{
		"folder": {folder},
		"since":  {strconv.FormatUint(uint64(since), 10)},
	}
	var resp MZPanelMessagesResp
	err := c.doJSON(ctx, path, q, mzpanelMaxJSONBytes, &resp)
	return resp, err
}

// GetRawMessage fetches the full RFC822 message for uid from folder (capped at 10 MiB).
func (c *MZPanelClient) GetRawMessage(ctx context.Context, serverID, address, folder string, uid uint32) ([]byte, error) {
	path := fmt.Sprintf("/v1/mail/servers/%s/mailboxes/%s/messages/%d", url.PathEscape(serverID), url.PathEscape(address), uid)
	q := url.Values{
		"folder": {folder},
		"format": {"raw"},
	}
	var resp struct {
		RawB64 string `json:"raw_b64"`
	}
	if err := c.doJSON(ctx, path, q, mzpanelMaxRawRespBytes, &resp); err != nil {
		return nil, err
	}
	cleaned := strings.NewReplacer("\r", "", "\n", "", " ", "", "\t", "").Replace(resp.RawB64)
	if cleaned == "" {
		return nil, nil
	}
	if base64.StdEncoding.DecodedLen(len(cleaned)) > mzpanelMaxRawBytes+4 {
		return nil, ErrMZPanelTooBig
	}
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(cleaned)
		if err != nil {
			return nil, fmt.Errorf("decoding raw message: %s", c.redact(err.Error()))
		}
	}
	if len(raw) > mzpanelMaxRawBytes {
		return nil, ErrMZPanelTooBig
	}
	return raw, nil
}

func parseMZPanelDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, time.RFC1123Z, time.RFC1123} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	if t, err := netmail.ParseDate(s); err == nil {
		return t
	}
	return time.Time{}
}

// SyncMZPanelInbox performs one poll cycle of an MZPanel mailbox INBOX.
// Fresh connections and uid_validity resets sync the newest 200 messages;
// steady-state polls use ?since=<lastUID+1> and never re-fetch already-synced UIDs.
func (sy *Syncer) SyncMZPanelInbox(ctx context.Context, client *MZPanelClient, m store.Mailbox) error {
	const folder = "INBOX"
	validity, lastUID, err := sy.store.MailboxFolderState(ctx, m.ID, folder)
	fresh := errors.Is(err, sql.ErrNoRows)
	if err != nil && !fresh {
		return err
	}
	saveCursor := func(v, uid uint32) {
		sy.store.SaveMailboxFolderState(context.WithoutCancel(ctx), m.ID, folder, v, uid)
	}
	resyncNewest := func() error {
		seen := map[uint32]bool{}
		var msgs []MZPanelMessageSummary
		var uidValidity, uidNext uint32
		for page := 0; page < mzpanelResyncLimit/mzpanelPageSize; page++ {
			resp, err := client.ListMessagesPage(ctx, m.ServerID, m.Email, folder, mzpanelPageSize, page)
			if err != nil {
				return err
			}
			if resp.UIDValidity != 0 {
				uidValidity = resp.UIDValidity
			}
			if resp.UIDNext > uidNext {
				uidNext = resp.UIDNext
			}
			for _, hdr := range resp.Messages {
				if hdr.UID == 0 || seen[hdr.UID] {
					continue
				}
				seen[hdr.UID] = true
				msgs = append(msgs, hdr)
				if len(msgs) >= mzpanelResyncLimit {
					break
				}
			}
			if len(msgs) >= mzpanelResyncLimit || len(resp.Messages) < mzpanelPageSize {
				break
			}
			if resp.Total > 0 && (page+1)*mzpanelPageSize >= resp.Total {
				break
			}
		}
		if len(msgs) == 0 {
			var cur uint32
			if uidNext > 0 {
				cur = uidNext - 1
			}
			saveCursor(uidValidity, cur)
			return nil
		}
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].UID < msgs[j].UID })
		var high uint32
		for _, hdr := range msgs {
			if err := sy.fetchAndDeliverMZPanel(ctx, client, m, folder, hdr); err != nil {
				return err
			}
			high = max(high, hdr.UID)
			saveCursor(uidValidity, high)
		}
		if uidNext > 0 && uidNext-1 > high {
			saveCursor(uidValidity, uidNext-1)
		}
		return nil
	}

	if fresh {
		return resyncNewest()
	}

	for page := 0; page < mzpanelMaxSincePages; page++ {
		since := lastUID + 1
		resp, err := client.ListMessagesSince(ctx, m.ServerID, m.Email, folder, since)
		if err != nil {
			return err
		}
		if resp.UIDValidity != 0 && validity != 0 && resp.UIDValidity != validity {
			return resyncNewest()
		}
		if validity == 0 && resp.UIDValidity != 0 {
			validity = resp.UIDValidity
		}
		var batch []MZPanelMessageSummary
		for _, hdr := range resp.Messages {
			if hdr.UID > lastUID {
				batch = append(batch, hdr)
			}
		}
		if len(batch) == 0 {
			if resp.UIDNext > 1 && resp.UIDNext-1 > lastUID {
				lastUID = resp.UIDNext - 1
				saveCursor(validity, lastUID)
			}
			return nil
		}
		sort.Slice(batch, func(i, j int) bool { return batch[i].UID < batch[j].UID })
		for _, hdr := range batch {
			if err := sy.fetchAndDeliverMZPanel(ctx, client, m, folder, hdr); err != nil {
				return err
			}
			lastUID = max(lastUID, hdr.UID)
			saveCursor(validity, lastUID)
		}
		if resp.UIDNext > 0 {
			if lastUID+1 >= resp.UIDNext {
				return nil
			}
		} else if len(resp.Messages) < mzpanelPageSize {
			return nil
		}
	}
	return nil
}

func (sy *Syncer) fetchAndDeliverMZPanel(ctx context.Context, client *MZPanelClient, m store.Mailbox, folder string, hdr MZPanelMessageSummary) error {
	raw, err := client.GetRawMessage(ctx, m.ServerID, m.Email, folder, hdr.UID)
	if errors.Is(err, ErrMZPanelTooBig) {
		slog.Warn("mzpanel message skipped: exceeds 10 MiB limit", "mailbox", m.Email, "uid", hdr.UID)
		return nil
	}
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	_, maxSizeMB, _ := sy.limits()
	limit := min(int64(maxSizeMB)<<20, int64(mzpanelMaxRawBytes))
	if int64(len(raw)) > limit {
		slog.Warn("mzpanel message skipped: exceeds max size", "mailbox", m.Email, "uid", hdr.UID, "size", len(raw))
		return nil
	}
	return sy.Deliver(ctx, m, raw, parseMZPanelDate(hdr.Date))
}

func (sy *Syncer) mzpanelLoop(ctx context.Context, id int64, wake chan struct{}) {
	backoff := 15 * time.Second
	for ctx.Err() == nil {
		m, err := sy.store.Mailbox(ctx, id)
		if err != nil || !m.Active || m.Kind != "mzpanel" {
			return
		}
		poll := sy.mzpanelPollInterval()
		tok, err := sy.store.MZPanelToken(ctx, m.MZPanelTokenID)
		if err != nil {
			sy.store.SetMailboxState(context.WithoutCancel(ctx), id, "needs_attention", "MZPanel API token missing; reconnect your MZPanel account")
			if !waitLoop(ctx, wake, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Minute)
			continue
		}
		client, err := NewMZPanelClient(tok.BaseURL, tok.Token)
		if err != nil {
			sy.store.SetMailboxState(context.WithoutCancel(ctx), id, "needs_attention", RedactToken(err.Error(), tok.Token))
			if !waitLoop(ctx, wake, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Minute)
			continue
		}

		err = sy.SyncMZPanelInbox(ctx, client, m)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			backoff = 15 * time.Second
			sy.store.SetMailboxState(ctx, id, "ok", "")
			if !waitLoop(ctx, wake, poll) {
				return
			}
			continue
		}

		var mzErr *MZPanelError
		switch {
		case errors.As(err, &mzErr) && mzErr.IsOffline():
			// Skip offline servers quietly and retry on the normal poll cadence.
			slog.Debug("mzpanel server offline, skipping", "mailbox", m.Email, "server", m.ServerName)
			if !waitLoop(ctx, wake, poll) {
				return
			}
		case errors.As(err, &mzErr) && mzErr.IsAuthError():
			msg := RedactToken(mzErr.Message, tok.Token)
			if msg == "" {
				msg = fmt.Sprintf("MZPanel token rejected (HTTP %d); reconnect with a valid mail:read token", mzErr.StatusCode)
			}
			slog.Warn("mzpanel auth error", "mailbox", m.Email, "status", mzErr.StatusCode)
			sy.store.SetMailboxState(context.WithoutCancel(ctx), id, "needs_attention", msg)
			if !waitLoop(ctx, wake, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Minute)
		case errors.As(err, &mzErr) && mzErr.IsRateLimit():
			wait := mzErr.RetryAfter
			if wait <= 0 {
				wait = backoff
			}
			slog.Warn("mzpanel rate limited", "mailbox", m.Email, "retry_after", wait)
			if !waitLoop(ctx, wake, wait) {
				return
			}
		default:
			msg := RedactToken(err.Error(), tok.Token)
			slog.Warn("mzpanel sync", "mailbox", m.Email, "err", msg)
			sy.store.SetMailboxState(context.WithoutCancel(ctx), id, "error", msg)
			if !waitLoop(ctx, wake, backoff) {
				return
			}
			backoff = min(backoff*2, 10*time.Minute)
		}
	}
}

func waitLoop(ctx context.Context, wake chan struct{}, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-t.C:
		return true
	}
}
