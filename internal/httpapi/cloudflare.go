package httpapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"mzinbox/internal/app"
	"mzinbox/internal/cloudflare"
	"mzinbox/internal/smtp"
	"mzinbox/internal/store"
)

func (s *Server) ingest(w http.ResponseWriter, r *http.Request) {
	want := s.a.Store.KV(r.Context(), "ingest_key")
	if want == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Ingest-Key")), []byte(want)) != 1 {
		writeErr(w, 401, "Bad ingest key")
		return
	}
	rcpt := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Rcpt-To")))
	if !s.a.RecipientOK(rcpt) {
		writeErr(w, 422, "No such mailbox here")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, smtp.HardMaxBytes))
	if err != nil {
		writeErr(w, 422, "Message too big")
		return
	}
	switch err := s.a.Deliver(r.Context(), r.Header.Get("X-Mail-From"), []string{rcpt}, raw, "cloudflare"); {
	case errors.Is(err, app.ErrTooBig):
		writeErr(w, 422, "Message too big")
	case errors.Is(err, app.ErrSender):
		writeErr(w, 422, "Sender not accepted here")
	case err != nil:
		writeErr(w, 503, "Temporary storage failure")
	default:
		writeJSON(w, 200, map[string]bool{"ok": true})
	}
}

func tokenHint(tok string) string {
	if len(tok) < 8 {
		return "••••"
	}
	return "••••" + tok[len(tok)-4:]
}

type cfPick struct {
	TokenID int64  `json:"token_id"`
	Token   string `json:"token"`
	Label   string `json:"label"`
}

func (s *Server) resolveCF(ctx context.Context, domain string, p cfPick, current int64) (int64, *cloudflare.Client, cloudflare.Zone, error) {
	if tok := strings.TrimSpace(p.Token); tok != "" {
		cf := cloudflare.NewClient(tok)
		z, err := cf.ZoneFor(ctx, domain)
		if err != nil {
			return 0, nil, cloudflare.Zone{}, fmt.Errorf("the new token can't see %s: %w", domain, err)
		}
		label := strings.TrimSpace(p.Label)
		if label == "" {
			label = z.Account.Name
		}
		id, err := s.a.Store.AddCFToken(ctx, label, tok)
		if err != nil {
			return 0, nil, cloudflare.Zone{}, errors.New("couldn't save the token")
		}
		return id, cf, z, nil
	}
	toks, err := s.a.Store.CFTokens(ctx)
	if err != nil {
		return 0, nil, cloudflare.Zone{}, err
	}
	if p.TokenID > 0 {
		for _, t := range toks {
			if t.ID == p.TokenID {
				cf := cloudflare.NewClient(t.Token)
				z, err := cf.ZoneFor(ctx, domain)
				if err != nil {
					return 0, nil, cloudflare.Zone{}, fmt.Errorf("token %q can't see %s: %w", t.Label, domain, err)
				}
				return t.ID, cf, z, nil
			}
		}
		return 0, nil, cloudflare.Zone{}, errors.New("that saved token no longer exists")
	}
	if len(toks) == 0 {
		return 0, nil, cloudflare.Zone{}, errors.New("add a Cloudflare API token first")
	}
	for i, t := range toks {
		if t.ID == current && i > 0 {
			toks[0], toks[i] = toks[i], toks[0]
		}
	}
	for _, t := range toks {
		cf := cloudflare.NewClient(t.Token)
		if z, err := cf.ZoneFor(ctx, domain); err == nil {
			return t.ID, cf, z, nil
		}
	}
	return 0, nil, cloudflare.Zone{}, fmt.Errorf("no saved Cloudflare token can see %s; add a token whose Zone Resources include it", domain)
}

type cfTokenView struct {
	ID        int64    `json:"id"`
	Label     string   `json:"label"`
	Hint      string   `json:"hint"`
	Accounts  []string `json:"accounts"`
	Zones     []string `json:"zones"`
	Domains   []string `json:"domains"`
	Error     string   `json:"error,omitempty"`
	CreatedAt int64    `json:"created_at"`
}

func (s *Server) tokenViews(ctx context.Context) ([]cfTokenView, error) {
	toks, err := s.a.Store.CFTokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]cfTokenView, len(toks))
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, t := range toks {
		v := cfTokenView{ID: t.ID, Label: t.Label, Hint: tokenHint(t.Token), Accounts: []string{}, Zones: []string{}, Domains: []string{}, CreatedAt: t.CreatedAt}
		for _, d := range s.a.Domains() {
			if d.Via == "cloudflare" && d.CFTokenID == t.ID {
				v.Domains = append(v.Domains, d.Name)
			}
		}
		out[i] = v
		wg.Add(1)
		go func(i int, tok string) {
			defer wg.Done()
			zs, err := cloudflare.NewClient(tok).Zones(ctx)
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			seen := map[string]bool{}
			for _, z := range zs {
				out[i].Zones = append(out[i].Zones, z.Name)
				if n := z.Account.Name; n != "" && !seen[n] {
					seen[n] = true
					out[i].Accounts = append(out[i].Accounts, n)
				}
			}
		}(i, t.Token)
	}
	wg.Wait()
	return out, nil
}

func (s *Server) cloudflareRoutes(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc) {
	list := func(w http.ResponseWriter, r *http.Request) {
		vs, err := s.tokenViews(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't read the tokens")
			return
		}
		writeJSON(w, 200, map[string]any{"tokens": vs, "worker": cloudflare.WorkerName})
	}
	mux.HandleFunc("GET /admin/api/cloudflare", guard(list))

	validate := func(ctx context.Context, tok string) ([]cloudflare.Zone, error) {
		if tok == "" {
			return nil, errors.New("paste a Cloudflare API token")
		}
		zs, err := cloudflare.NewClient(tok).Zones(ctx)
		if err != nil {
			return nil, fmt.Errorf("Cloudflare didn't accept that token: %w", err)
		}
		if len(zs) == 0 {
			return nil, errors.New("the token works but sees no zones; set its Zone Resources to the domains you will add")
		}
		return zs, nil
	}

	mux.HandleFunc("POST /admin/api/cloudflare/tokens", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token, Label string }
		if !readJSON(w, r, &in) {
			return
		}
		tok := strings.TrimSpace(in.Token)
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		zs, err := validate(ctx, tok)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		label := strings.TrimSpace(in.Label)
		if label == "" {
			label = zs[0].Account.Name
		}
		if _, err := s.a.Store.AddCFToken(r.Context(), label, tok); err != nil {
			writeErr(w, 500, "Couldn't save the token")
			return
		}
		list(w, r)
	}))

	mux.HandleFunc("PATCH /admin/api/cloudflare/tokens/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var in struct{ Token, Label *string }
		if !readJSON(w, r, &in) {
			return
		}
		if in.Token != nil {
			tok := strings.TrimSpace(*in.Token)
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			if _, err := validate(ctx, tok); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			for _, d := range s.a.Domains() {
				if d.Via == "cloudflare" && d.CFTokenID == id {
					if _, err := cloudflare.NewClient(tok).ZoneFor(ctx, d.Name); err != nil {
						writeErr(w, 400, "The new token can't see "+d.Name+", which uses this one")
						return
					}
				}
			}
			if err := s.a.Store.UpdateCFTokenSecret(r.Context(), id, tok); err != nil {
				writeErr(w, 500, "Couldn't save the token")
				return
			}
		}
		if in.Label != nil && strings.TrimSpace(*in.Label) != "" {
			s.a.Store.UpdateCFTokenLabel(r.Context(), id, *in.Label)
		}
		list(w, r)
	}))

	mux.HandleFunc("DELETE /admin/api/cloudflare/tokens/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		toks, err := s.a.Store.CFTokens(r.Context())
		if err != nil {
			writeErr(w, 500, "Couldn't read the tokens")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		moves := map[string]int64{}
		var stuck []string
		for _, d := range s.a.Domains() {
			if d.Via != "cloudflare" || d.CFTokenID != id {
				continue
			}
			moved := false
			for _, t := range toks {
				if t.ID == id {
					continue
				}
				if _, err := cloudflare.NewClient(t.Token).ZoneFor(ctx, d.Name); err == nil {
					moves[d.Name], moved = t.ID, true
					break
				}
			}
			if !moved {
				stuck = append(stuck, d.Name)
			}
		}
		if len(stuck) > 0 {
			writeErr(w, 409, "No other saved token can manage "+strings.Join(stuck, ", ")+". Add one that can, or switch those domains to direct MX first.")
			return
		}
		for name, to := range moves {
			s.a.Store.ReassignDomainCFToken(r.Context(), name, to)
		}
		if err := s.a.Store.DeleteCFToken(r.Context(), id); err != nil {
			writeErr(w, 500, "Couldn't remove the token")
			return
		}
		_ = s.a.ReloadDomains(r.Context())
		list(w, r)
	}))

	mux.HandleFunc("PUT /admin/api/domains/{name}/token", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			TokenID int64 `json:"token_id"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		name := r.PathValue("name")
		d, ok := s.domain(name)
		if !ok {
			writeErr(w, 404, "No such domain")
			return
		}
		if d.Via != "cloudflare" || in.TokenID <= 0 {
			writeErr(w, 400, "Pick a saved token for a Cloudflare domain")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		id, _, _, err := s.resolveCF(ctx, name, cfPick{TokenID: in.TokenID}, d.CFTokenID)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if err := s.a.SetDomainVia(r.Context(), name, "cloudflare", id); err != nil {
			writeErr(w, 500, "Couldn't save")
			return
		}
		writeJSON(w, 200, map[string]any{"domains": s.a.Domains()})
	}))

	mux.HandleFunc("PUT /admin/api/domains/{name}/via", guard(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Via string
			cfPick
		}
		if !readJSON(w, r, &in) {
			return
		}
		name := r.PathValue("name")
		if !s.hasDomain(name) {
			writeErr(w, 404, "No such domain")
			return
		}
		if err := s.switchVia(r, name, in.Via, in.cfPick); err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"domains": s.a.Domains()})
	}))
}

func (s *Server) domain(name string) (store.Domain, bool) {
	for _, d := range s.a.Domains() {
		if d.Name == name {
			return d, true
		}
	}
	return store.Domain{}, false
}

func (s *Server) hasDomain(name string) bool { _, ok := s.domain(name); return ok }

func (s *Server) switchVia(r *http.Request, name, via string, p cfPick) error {
	if via != "cloudflare" && via != "mx" {
		return errors.New(`via must be "cloudflare" or "mx"`)
	}
	if via == "mx" && s.a.Cfg.Hostname == "" {
		return errors.New("set MZINBOX_HOSTNAME before switching to direct MX")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	d, _ := s.domain(name)
	id, cf, z, err := s.resolveCF(ctx, name, p, d.CFTokenID)
	if err != nil {
		return err
	}
	step := func(what string, err error) error {
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	if via == "cloudflare" {
		if err := step("Deploying the Worker", cf.DeployWorker(ctx, z.Account.ID, s.publicBase(r)+"/api/ingest", s.a.IngestKey(ctx))); err != nil {
			return err
		}
		if err := step("Turning on Email Routing", cf.EnableRouting(ctx, z, name)); err != nil {
			return err
		}
		if err := step("Setting the catch-all rule", cf.CatchAllToWorker(ctx, z.ID)); err != nil {
			return err
		}
	} else if err := step("Turning off Email Routing", cf.DisableRouting(ctx, z, name, s.a.Cfg.Hostname)); err != nil {
		return err
	}
	slog.Info("domain receive mode", "domain", name, "via", via, "token", id)
	return s.a.SetDomainVia(r.Context(), name, via, id)
}

func (s *Server) checkCloudflare(ctx context.Context, name string) (bool, string) {
	d, _ := s.domain(name)
	_, cf, z, err := s.resolveCF(ctx, name, cfPick{}, d.CFTokenID)
	if err != nil {
		return false, err.Error()
	}
	return cf.RoutingState(ctx, z, name)
}

// MigrateWorkers moves Cloudflare domains still routed to the legacy Worker
// onto the current mzinbox-ingest Worker at startup.
func (s *Server) MigrateWorkers(ctx context.Context) {
	base := strings.TrimSuffix(s.a.Cfg.PublicURL, "/")
	if base == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	deployed := map[string]bool{}
	old := map[string]*cloudflare.Client{}
	for _, d := range s.a.Domains() {
		if d.Via != "cloudflare" {
			continue
		}
		_, cf, z, err := s.resolveCF(ctx, d.Name, cfPick{}, d.CFTokenID)
		if err != nil {
			slog.Warn("worker migration: no token", "domain", d.Name, "err", err)
			continue
		}
		var ca struct {
			Actions []struct {
				Type  string   `json:"type"`
				Value []string `json:"value"`
			} `json:"actions"`
		}
		if err := cf.Call(ctx, http.MethodGet, "/zones/"+url.PathEscape(z.ID)+"/email/routing/rules/catch_all", nil, &ca); err != nil {
			continue
		}
		if len(ca.Actions) == 0 || len(ca.Actions[0].Value) == 0 || ca.Actions[0].Value[0] != cloudflare.LegacyWorkerName {
			continue
		}
		if !deployed[z.Account.ID] {
			if err := cf.DeployWorker(ctx, z.Account.ID, base+"/api/ingest", s.a.IngestKey(ctx)); err != nil {
				slog.Warn("worker migration: deploy", "domain", d.Name, "err", err)
				continue
			}
			deployed[z.Account.ID] = true
		}
		if err := cf.CatchAllToWorker(ctx, z.ID); err != nil {
			slog.Warn("worker migration: catch-all", "domain", d.Name, "err", err)
			continue
		}
		old[z.Account.ID] = cf
		slog.Info("worker migrated", "domain", d.Name, "worker", cloudflare.WorkerName)
	}
	for acc, cf := range old {
		if err := cf.Call(ctx, http.MethodDelete, "/accounts/"+url.PathEscape(acc)+"/workers/scripts/"+cloudflare.LegacyWorkerName, nil, nil); err != nil {
			slog.Warn("worker migration: removing the old Worker", "err", err)
		}
	}
}
