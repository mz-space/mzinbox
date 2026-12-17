// Package cloudflare implements the Cloudflare REST API client used to
// manage Email Routing, DNS MX records, and the ingest Email Worker.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

const (
	// WorkerName is the Cloudflare Email Worker script name deployed by MZInbox.
	WorkerName = "mzinbox-ingest"
	// LegacyWorkerName is the Worker name from before the MZTemp -> MZInbox rename.
	LegacyWorkerName = "mztemp-ingest"
)

// BaseURL is the Cloudflare API root (exported as a variable so tests can override it).
var BaseURL = "https://api.cloudflare.com/client/v4"

// WorkerJS is the Email Worker script that forwards raw mail to /api/ingest.
const WorkerJS = `// MZInbox ingest: Cloudflare Email Routing -> MZInbox over HTTPS.
export default {
  async email(message, env) {
    const res = await fetch(env.INGEST_URL, {
      method: "POST",
      headers: {
        "Content-Type": "message/rfc822",
        "X-Ingest-Key": env.INGEST_KEY,
        "X-Mail-From": message.from,
        "X-Rcpt-To": message.to,
      },
      body: message.raw,
    });
    if (res.ok) return;
    let reason = "Temporary failure, try again later";
    try { reason = (await res.json()).error.message || reason; } catch (e) {}
    if (res.status >= 400 && res.status < 500) { message.setReject(reason); return; }
    throw new Error("MZInbox ingest " + res.status + ": " + reason);
  },
};
`

// Client calls the Cloudflare v4 API using a bearer API token.
type Client struct {
	token, base string
	hc          *http.Client
}

// NewClient constructs a Cloudflare API client for the given API token.
func NewClient(token string) *Client {
	return &Client{token: token, base: BaseURL, hc: &http.Client{Timeout: 20 * time.Second}}
}

// Error carries Cloudflare's own API error messages, shown to the admin verbatim.
type Error struct {
	Status int
	Msgs   []string
}

func (e *Error) Error() string {
	if len(e.Msgs) == 0 {
		return fmt.Sprintf("Cloudflare returned HTTP %d", e.Status)
	}
	return strings.Join(e.Msgs, "; ")
}

func (c *Client) send(ctx context.Context, method, path, ctype string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("can't reach Cloudflare: %w", err)
	}
	defer res.Body.Close()
	var env struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&env)
	if !env.Success || res.StatusCode >= 300 {
		e := &Error{Status: res.StatusCode}
		for _, x := range env.Errors {
			e.Msgs = append(e.Msgs, x.Message)
		}
		return e
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// Call executes a JSON request against the Cloudflare API.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	return c.send(ctx, method, path, "application/json", body, out)
}

// Zone represents a Cloudflare DNS zone.
type Zone struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
}

// ZoneFor finds the zone holding domain (e.g. mail.example.com -> example.com).
func (c *Client) ZoneFor(ctx context.Context, domain string) (Zone, error) {
	labels := strings.Split(domain, ".")
	for i := 0; i+1 < len(labels); i++ {
		var zs []Zone
		if err := c.Call(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(strings.Join(labels[i:], ".")), nil, &zs); err != nil {
			return Zone{}, err
		}
		if len(zs) > 0 {
			return zs[0], nil
		}
	}
	return Zone{}, fmt.Errorf("no Cloudflare zone for %s is visible to this token", domain)
}

// Zones lists the zones visible to the token (up to 500).
func (c *Client) Zones(ctx context.Context) ([]Zone, error) {
	out := []Zone{}
	for page := 1; page <= 10; page++ {
		var zs []Zone
		if err := c.Call(ctx, http.MethodGet, fmt.Sprintf("/zones?per_page=50&page=%d", page), nil, &zs); err != nil {
			return nil, err
		}
		out = append(out, zs...)
		if len(zs) < 50 {
			break
		}
	}
	return out, nil
}

// DeployWorker uploads (or replaces) the ingest Worker with its two bindings.
func (c *Client) DeployWorker(ctx context.Context, account, ingestURL, key string) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	meta, _ := json.Marshal(map[string]any{
		"main_module": "worker.js", "compatibility_date": "2025-01-01",
		"bindings": []map[string]string{
			{"type": "plain_text", "name": "INGEST_URL", "text": ingestURL},
			{"type": "secret_text", "name": "INGEST_KEY", "text": key},
		},
	})
	mh := textproto.MIMEHeader{}
	mh.Set("Content-Disposition", `form-data; name="metadata"`)
	mh.Set("Content-Type", "application/json")
	p, _ := mw.CreatePart(mh)
	_, _ = p.Write(meta)
	wh := textproto.MIMEHeader{}
	wh.Set("Content-Disposition", `form-data; name="worker.js"; filename="worker.js"`)
	wh.Set("Content-Type", "application/javascript+module")
	p, _ = mw.CreatePart(wh)
	_, _ = p.Write([]byte(WorkerJS))
	_ = mw.Close()
	return c.send(ctx, http.MethodPut, "/accounts/"+url.PathEscape(account)+"/workers/scripts/"+WorkerName, mw.FormDataContentType(), &buf, nil)
}

// Record represents a Cloudflare DNS record.
type Record struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	Priority int    `json:"priority"`
}

// MXRecords lists MX records for name in zone.
func (c *Client) MXRecords(ctx context.Context, zone, name string) ([]Record, error) {
	var rs []Record
	err := c.Call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zone)+"/dns_records?type=MX&per_page=100&name="+url.QueryEscape(name), nil, &rs)
	return rs, err
}

const errRoutingPerm = "the token can't change Email Routing settings; add Zone · Zone Settings · Edit to it"

// EnableRouting turns Email Routing on for domain. Non-Cloudflare MX records
// are removed first (after verifying permissions) and restored on failure.
func (c *Client) EnableRouting(ctx context.Context, z Zone, domain string) error {
	var probe any
	if err := c.Call(ctx, http.MethodGet, "/zones/"+url.PathEscape(z.ID)+"/email/routing", nil, &probe); err != nil {
		var ce *Error
		if errors.As(err, &ce) && (ce.Status == 401 || ce.Status == 403) {
			return errors.New(errRoutingPerm)
		}
		return err
	}
	rs, err := c.MXRecords(ctx, z.ID, domain)
	if err != nil {
		return err
	}
	var removed []Record
	restore := func() {
		for _, r := range removed {
			_ = c.Call(context.WithoutCancel(ctx), http.MethodPost, "/zones/"+url.PathEscape(z.ID)+"/dns_records", map[string]any{
				"type": "MX", "name": r.Name, "content": r.Content, "priority": r.Priority, "ttl": 1,
			}, nil)
		}
	}
	for _, r := range rs {
		if strings.HasSuffix(strings.TrimSuffix(r.Content, "."), "mx.cloudflare.net") {
			continue
		}
		if err := c.Call(ctx, http.MethodDelete, "/zones/"+url.PathEscape(z.ID)+"/dns_records/"+url.PathEscape(r.ID), nil, nil); err != nil {
			restore()
			return err
		}
		removed = append(removed, r)
	}
	body := map[string]string{}
	if domain != z.Name {
		body["name"] = domain
	}
	if err := c.Call(ctx, http.MethodPost, "/zones/"+url.PathEscape(z.ID)+"/email/routing/dns", body, nil); err != nil {
		restore()
		return err
	}
	return nil
}

// CatchAllToWorker routes every address of the zone to the ingest Worker.
func (c *Client) CatchAllToWorker(ctx context.Context, zone string) error {
	return c.Call(ctx, http.MethodPut, "/zones/"+url.PathEscape(zone)+"/email/routing/rules/catch_all", map[string]any{
		"name": "MZInbox", "enabled": true,
		"matchers": []map[string]string{{"type": "all"}},
		"actions":  []map[string]any{{"type": "worker", "value": []string{WorkerName}}},
	}, nil)
}

// DisableRouting removes Cloudflare's routing records for domain and restores
// an MX record pointing at host.
func (c *Client) DisableRouting(ctx context.Context, z Zone, domain, host string) error {
	body := map[string]string{}
	if domain != z.Name {
		body["name"] = domain
	}
	if err := c.Call(ctx, http.MethodDelete, "/zones/"+url.PathEscape(z.ID)+"/email/routing/dns", body, nil); err != nil {
		return err
	}
	return c.Call(ctx, http.MethodPost, "/zones/"+url.PathEscape(z.ID)+"/dns_records", map[string]any{
		"type": "MX", "name": domain, "content": host, "priority": 10, "ttl": 1,
	}, nil)
}

// RoutingState reports whether Email Routing and the catch-all worker are healthy.
func (c *Client) RoutingState(ctx context.Context, z Zone, domain string) (bool, string) {
	var st struct {
		Enabled bool   `json:"enabled"`
		Status  string `json:"status"`
	}
	if err := c.Call(ctx, http.MethodGet, "/zones/"+url.PathEscape(z.ID)+"/email/routing", nil, &st); err != nil {
		return false, err.Error()
	}
	var ca struct {
		Enabled bool `json:"enabled"`
		Actions []struct {
			Type  string   `json:"type"`
			Value []string `json:"value"`
		} `json:"actions"`
	}
	if err := c.Call(ctx, http.MethodGet, "/zones/"+url.PathEscape(z.ID)+"/email/routing/rules/catch_all", nil, &ca); err != nil {
		return false, err.Error()
	}
	toWorker := ca.Enabled && len(ca.Actions) > 0 && ca.Actions[0].Type == "worker" && len(ca.Actions[0].Value) > 0 && ca.Actions[0].Value[0] == WorkerName
	switch {
	case !st.Enabled:
		return false, "Email Routing is off for this zone"
	case !toWorker:
		return false, "The catch-all doesn't send to " + WorkerName
	}
	rs, err := c.MXRecords(ctx, z.ID, domain)
	if err == nil {
		for _, r := range rs {
			if strings.HasSuffix(strings.TrimSuffix(r.Content, "."), "mx.cloudflare.net") {
				return true, "Cloudflare Email Routing"
			}
		}
		return false, "No Cloudflare MX record on " + domain + " yet"
	}
	return true, "Cloudflare Email Routing"
}
