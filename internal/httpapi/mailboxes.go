package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/mailbox"
	"mzinbox/internal/store"
)

var mailboxPresets = map[string]struct {
	Host string
	Port int
}{
	"gmail":   {"imap.gmail.com", 993},
	"outlook": {"outlook.office365.com", 993},
}

type mailboxView struct {
	store.Mailbox
	Messages int `json:"messages"`
}

func (s *Server) mailboxList(ctx context.Context, owner int64) ([]mailboxView, error) {
	list, err := s.a.Store.MailboxesOf(ctx, owner)
	if err != nil {
		return nil, err
	}
	counts := s.a.Store.MailboxMessageCountsOf(ctx, owner)
	out := make([]mailboxView, len(list))
	for i, m := range list {
		out[i] = mailboxView{Mailbox: m, Messages: counts[m.ID]}
	}
	return out, nil
}

func (s *Server) msRedirect(r *http.Request) string {
	return s.publicBase(r) + "/admin/oauth/microsoft"
}

func (s *Server) mailboxRoom(ctx context.Context, u *store.User) (int, bool) {
	if u.IsAdmin() {
		return -1, true
	}
	limit := s.a.S().MailboxesPerUser
	have := s.a.Store.MailboxCount(ctx, u.ID)
	return limit - have, have < limit
}

func (s *Server) mailboxRoutes(mux *http.ServeMux) {
	mine := func(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if u == nil {
				writeErr(w, 401, "Sign in first")
				return
			}
			h(w, r, u)
		}
	}
	mineOrKey := func(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			u := s.sessionUser(r)
			if u == nil {
				if k := s.requestKey(r); k != nil && k.OwnerID != 0 {
					if !s.a.Limit.Allow("key:"+k.ID, k.PerMin, time.Minute) {
						writeErr(w, 429, "API key rate limit reached ("+strconv.Itoa(k.PerMin)+"/min)")
						return
					}
					u, _ = s.a.Store.UserByID(r.Context(), k.OwnerID)
				}
			}
			if u == nil {
				writeErr(w, 401, "Sign in or send a personal API key")
				return
			}
			h(w, r, u)
		}
	}
	listFor := func(w http.ResponseWriter, r *http.Request, u *store.User, extra map[string]any) {
		vs, err := s.mailboxList(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't read the mailboxes")
			return
		}
		gMeta := s.a.Store.MailboxGroupMetas(r.Context(), u.ID)
		tMeta := s.a.Store.MailboxTagMetas(r.Context(), u.ID)
		for _, m := range vs {
			if m.Group != "" {
				g, ok := gMeta[m.Group]
				if !ok {
					g = store.MailboxGroupMeta{Name: m.Group, Color: "#10b981", Icon: "folder"}
				}
				g.Count++
				gMeta[m.Group] = g
			}
			for _, tg := range m.Tags {
				tm, ok := tMeta[tg]
				if !ok {
					tm = store.MailboxTagMeta{Name: tg, Color: "#6366f1"}
				}
				tm.Count++
				tMeta[tg] = tm
			}
		}
		groups := make([]store.MailboxGroupMeta, 0, len(gMeta))
		for _, g := range gMeta {
			groups = append(groups, g)
		}
		sort.Slice(groups, func(i, j int) bool { return strings.ToLower(groups[i].Name) < strings.ToLower(groups[j].Name) })
		tags := make([]store.MailboxTagMeta, 0, len(tMeta))
		for _, tg := range tMeta {
			tags = append(tags, tg)
		}
		sort.Slice(tags, func(i, j int) bool { return tags[i].Name < tags[j].Name })

		left, _ := s.mailboxRoom(r.Context(), u)
		out := map[string]any{
			"mailboxes": vs, "groups": groups, "tags": tags, "room": left,
			"outlook": map[string]any{"configured": s.a.Cfg.MSClientID != "", "redirect_uri": s.msRedirect(r)},
		}
		for k, v := range extra {
			out[k] = v
		}
		writeJSON(w, 200, out)
	}
	mux.HandleFunc("GET /api/me/mailboxes", mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) { listFor(w, r, u, nil) }))

	full := func(w http.ResponseWriter) {
		writeErr(w, 403, "You've reached the number of mailboxes your account can connect ("+strconv.Itoa(s.a.S().MailboxesPerUser)+")")
	}

	mux.HandleFunc("POST /api/me/mailboxes", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Kind, Email, Password, Host, Username, Label, Group string
			Tags                                                []string
			Port                                                int
		}
		if !readJSON(w, r, &in) {
			return
		}
		m := store.Mailbox{
			Kind: in.Kind, Email: strings.ToLower(strings.TrimSpace(in.Email)), Label: strings.TrimSpace(in.Label),
			Group: store.NormalizeGroup(in.Group), Tags: store.NormalizeTags(in.Tags),
			Host: strings.TrimSpace(in.Host), Port: in.Port, Username: strings.TrimSpace(in.Username), OwnerID: u.ID,
		}
		if _, err := mailParse(m.Email); err != nil {
			writeErr(w, 400, "Enter the account's email address")
			return
		}
		if _, ok := s.mailboxRoom(r.Context(), u); !ok && !s.a.Store.HasMailbox(r.Context(), u.ID, m.Email) {
			full(w)
			return
		}
		switch m.Kind {
		case "gmail":
			m.Host, m.Port = mailboxPresets["gmail"].Host, mailboxPresets["gmail"].Port
		case "imap":
			if m.Host == "" {
				writeErr(w, 400, "Enter the IMAP server")
				return
			}
			if m.Port == 0 {
				m.Port = 993
			}
		default:
			writeErr(w, 400, "Outlook accounts connect with \"Sign in with Microsoft\" or a pasted token")
			return
		}
		if m.Username == "" {
			m.Username = m.Email
		}
		m.Secret = strings.ReplaceAll(strings.TrimSpace(in.Password), " ", "")
		if m.Secret == "" {
			writeErr(w, 400, "Enter the app password")
			return
		}
		if err := s.a.Sync.Test(r.Context(), &m); err != nil {
			msg := err.Error()
			if m.Kind == "gmail" {
				msg += ". Use an app password (Google Account → Security → 2-Step Verification → App passwords), not the normal password."
			}
			writeErr(w, 400, msg)
			return
		}
		id, err := s.a.Store.SaveMailbox(r.Context(), m)
		if err != nil {
			writeErr(w, 500, "Couldn't save the mailbox")
			return
		}
		s.a.Sync.Restart(id)
		listFor(w, r, u, nil)
	}))

	mux.HandleFunc("POST /api/me/mailboxes/import", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Text  string   `json:"text"`
			Group string   `json:"group"`
			Tags  []string `json:"tags"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		impGroup := store.NormalizeGroup(in.Group)
		impTags := store.NormalizeTags(in.Tags)
		type lineResult struct {
			Line  int    `json:"line"`
			Email string `json:"email"`
			Kind  string `json:"kind"`
			OK    bool   `json:"ok"`
			Error string `json:"error,omitempty"`
		}
		results := []lineResult{}
		added := 0
		for i, raw := range strings.Split(in.Text, "\n") {
			if strings.TrimSpace(raw) == "" || strings.HasPrefix(strings.TrimSpace(raw), "#") {
				continue
			}
			res := lineResult{Line: i + 1}
			pl := mailbox.ParseAccountLine(raw)
			res.Email, res.Kind = pl.Email, pl.Kind
			if pl.Err != "" {
				res.Error = pl.Err
				results = append(results, res)
				continue
			}
			if pl.Kind == "mzpanel" {
				res.Error = "use MZPanel or Bulk import to pick mailboxes for this token"
				results = append(results, res)
				continue
			}
			m := pl.Mailbox
			m.OwnerID = u.ID
			m.Group = impGroup
			m.Tags = impTags
			if _, ok := s.mailboxRoom(r.Context(), u); !ok && !s.a.Store.HasMailbox(r.Context(), u.ID, m.Email) {
				res.Error = "mailbox limit reached for your account"
				results = append(results, res)
				continue
			}
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			err := s.a.Sync.Test(ctx, &m)
			cancel()
			if err != nil {
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			id, err := s.a.Store.SaveMailbox(r.Context(), m)
			if err != nil {
				res.Error = "couldn't save"
				results = append(results, res)
				continue
			}
			s.a.Sync.Restart(id)
			res.OK = true
			added++
			results = append(results, res)
		}
		listFor(w, r, u, map[string]any{"results": results, "added": added})
	}))

	mux.HandleFunc("POST /api/me/mailboxes/bulk", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Text   string   `json:"text"`
			Lines  []string `json:"lines"`
			DryRun bool     `json:"dry_run"`
			Group  string   `json:"group"`
			Tags   []string `json:"tags"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		bulkGroup := store.NormalizeGroup(in.Group)
		bulkTags := store.NormalizeTags(in.Tags)
		text := in.Text
		if text == "" && len(in.Lines) > 0 {
			text = strings.Join(in.Lines, "\n")
		}
		type bulkResult struct {
			Line      int    `json:"line"`
			Email     string `json:"email,omitempty"`
			Kind      string `json:"kind,omitempty"`
			Provider  string `json:"provider,omitempty"`
			Auth      string `json:"auth,omitempty"`
			Host      string `json:"host,omitempty"`
			Status    string `json:"status"`
			OK        bool   `json:"ok"`
			Duplicate bool   `json:"duplicate,omitempty"`
			Action    string `json:"action,omitempty"`
			Error     string `json:"error,omitempty"`
		}
		results := []bulkResult{}
		left, _ := s.mailboxRoom(r.Context(), u)
		limit := s.a.S().MailboxesPerUser
		seenEmails := map[string]bool{}
		seenMZP := map[string]bool{}
		slotsUsed := 0
		validCount, invalidCount, dupCount, limitCount, mzpCount, added, failed := 0, 0, 0, 0, 0, 0, 0

		for i, raw := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			pl := mailbox.ParseAccountLine(trimmed)
			res := bulkResult{
				Line:     i + 1,
				Email:    pl.Email,
				Kind:     pl.Kind,
				Provider: mailbox.ProviderOf(pl.Mailbox),
				Auth:     pl.Auth,
			}
			if pl.Kind == "imap" && pl.Host != "" {
				res.Host = fmt.Sprintf("%s:%d", pl.Host, pl.Port)
			} else if pl.Kind == "mzpanel" && pl.Host != "" {
				res.Host = pl.Host
			}
			if pl.Err != "" {
				res.Status = "invalid"
				res.Error = pl.Err
				invalidCount++
				results = append(results, res)
				continue
			}
			if pl.Kind == "mzpanel" {
				key := pl.Host + "\x00" + pl.Secret
				if seenMZP[key] {
					res.Status = "duplicate"
					res.Duplicate = true
					res.Error = "duplicate MZPanel token in input"
					dupCount++
					results = append(results, res)
					continue
				}
				seenMZP[key] = true
				mzpCount++
				res.Action = "pick_mzpanel"
				res.Status = "mzpanel_pick"
				if in.DryRun {
					res.OK = true
				} else {
					res.Error = "pick mailboxes from this MZPanel token to connect"
				}
				results = append(results, res)
				continue
			}
			if _, err := mailParse(pl.Email); err != nil {
				res.Status = "invalid"
				res.Error = "invalid email address"
				invalidCount++
				results = append(results, res)
				continue
			}
			if seenEmails[pl.Email] {
				res.Status = "duplicate"
				res.Duplicate = true
				res.Error = "duplicate in input"
				dupCount++
				results = append(results, res)
				continue
			}
			seenEmails[pl.Email] = true
			if s.a.Store.HasMailbox(r.Context(), u.ID, pl.Email) {
				res.Status = "duplicate"
				res.Duplicate = true
				res.Error = "already connected"
				dupCount++
				results = append(results, res)
				continue
			}
			if !u.IsAdmin() && slotsUsed >= left {
				res.Status = "limit_exceeded"
				res.Error = fmt.Sprintf("exceeds mailbox limit (%d)", limit)
				limitCount++
				results = append(results, res)
				continue
			}
			if in.DryRun {
				slotsUsed++
				validCount++
				res.Status = "valid"
				res.OK = true
				results = append(results, res)
				continue
			}
			m := pl.Mailbox
			m.OwnerID = u.ID
			m.Group = bulkGroup
			m.Tags = bulkTags
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			err := s.a.Sync.Test(ctx, &m)
			cancel()
			if err != nil {
				res.Status = "error"
				res.Error = err.Error()
				failed++
				results = append(results, res)
				continue
			}
			m.Group = bulkGroup
			m.Tags = bulkTags
			id, err := s.a.Store.SaveMailbox(r.Context(), m)
			if err != nil {
				res.Status = "error"
				res.Error = "couldn't save"
				failed++
				results = append(results, res)
				continue
			}
			s.a.Sync.Restart(id)
			slotsUsed++
			added++
			res.Status = "connected"
			res.OK = true
			results = append(results, res)
		}

		if in.DryRun {
			writeJSON(w, 200, map[string]any{
				"dry_run":        true,
				"results":        results,
				"valid":          validCount,
				"invalid":        invalidCount,
				"duplicates":     dupCount,
				"limit_exceeded": limitCount,
				"mzpanel":        mzpCount,
				"room":           left,
				"limit":          limit,
			})
			return
		}
		listFor(w, r, u, map[string]any{
			"dry_run":        false,
			"results":        results,
			"added":          added,
			"failed":         failed,
			"invalid":        invalidCount,
			"duplicates":     dupCount,
			"limit_exceeded": limitCount,
			"mzpanel":        mzpCount,
			"limit":          limit,
		})
	}))

	mux.HandleFunc("POST /api/me/mailboxes/mzpanel/discover", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Token   string `json:"token"`
			BaseURL string `json:"base_url"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		client, err := mailbox.NewMZPanelClient(in.BaseURL, in.Token)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		servers, err := client.ListAllMail(ctx)
		if err != nil {
			var mzErr *mailbox.MZPanelError
			switch {
			case errors.As(err, &mzErr) && mzErr.IsAuthError():
				msg := "MZPanel rejected the API token — check that it is valid and has the mail:read scope"
				if mzErr.Message != "" {
					msg = mailbox.RedactToken(mzErr.Message, in.Token)
				}
				writeErr(w, 400, msg)
			case errors.As(err, &mzErr) && mzErr.IsRateLimit():
				writeErr(w, 429, "MZPanel rate limit reached; wait a moment and try again")
			default:
				writeErr(w, 400, mailbox.RedactToken(err.Error(), in.Token))
			}
			return
		}
		type mbItem struct {
			Address   string `json:"address"`
			Name      string `json:"name"`
			Kind      string `json:"kind"`
			Status    string `json:"status"`
			Connected bool   `json:"connected"`
		}
		type srvItem struct {
			ServerID   string   `json:"server_id"`
			ServerName string   `json:"server_name"`
			IsOnline   bool     `json:"is_online"`
			Domains    []string `json:"domains"`
			Mailboxes  []mbItem `json:"mailboxes"`
		}
		outServers := make([]srvItem, 0, len(servers))
		for _, sv := range servers {
			item := srvItem{
				ServerID:   string(sv.ServerID),
				ServerName: sv.ServerName,
				IsOnline:   sv.IsOnline,
				Domains:    sv.Domains,
				Mailboxes:  []mbItem{},
			}
			if item.Domains == nil {
				item.Domains = []string{}
			}
			for _, mb := range sv.Mailboxes {
				addr := strings.ToLower(strings.TrimSpace(mb.Address))
				if addr == "" {
					continue
				}
				kind := strings.ToLower(strings.TrimSpace(mb.Kind))
				if kind == "" {
					kind = "user"
				}
				item.Mailboxes = append(item.Mailboxes, mbItem{
					Address:   addr,
					Name:      strings.TrimSpace(mb.Name),
					Kind:      kind,
					Status:    strings.TrimSpace(mb.Status),
					Connected: s.a.Store.HasMailbox(r.Context(), u.ID, addr),
				})
			}
			outServers = append(outServers, item)
		}
		left, _ := s.mailboxRoom(r.Context(), u)
		writeJSON(w, 200, map[string]any{
			"base_url": client.BaseURL(),
			"servers":  outServers,
			"room":     left,
		})
	}))

	mux.HandleFunc("POST /api/me/mailboxes/mzpanel", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Token     string   `json:"token"`
			BaseURL   string   `json:"base_url"`
			Group     string   `json:"group"`
			Tags      []string `json:"tags"`
			Mailboxes []struct {
				ServerID   string `json:"server_id"`
				ServerName string `json:"server_name"`
				Address    string `json:"address"`
				Name       string `json:"name"`
				Kind       string `json:"kind"`
			} `json:"mailboxes"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		client, err := mailbox.NewMZPanelClient(in.BaseURL, in.Token)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if len(in.Mailboxes) == 0 {
			writeErr(w, 400, "Select at least one mailbox")
			return
		}
		type selItem struct {
			email, serverID, serverName, name string
		}
		seen := map[string]bool{}
		selected := make([]selItem, 0, len(in.Mailboxes))
		newCount := 0
		for _, item := range in.Mailboxes {
			email := strings.ToLower(strings.TrimSpace(item.Address))
			if _, err := mailParse(email); err != nil {
				writeErr(w, 400, "Invalid mailbox address: "+email)
				return
			}
			sid := strings.TrimSpace(item.ServerID)
			if sid == "" {
				writeErr(w, 400, "Missing server ID for "+email)
				return
			}
			if seen[email] {
				continue
			}
			seen[email] = true
			if !s.a.Store.HasMailbox(r.Context(), u.ID, email) {
				newCount++
			}
			selected = append(selected, selItem{
				email:      email,
				serverID:   sid,
				serverName: strings.TrimSpace(item.ServerName),
				name:       strings.TrimSpace(item.Name),
			})
		}
		if !u.IsAdmin() {
			left, _ := s.mailboxRoom(r.Context(), u)
			if newCount > left {
				if left <= 0 {
					full(w)
				} else {
					noun := "mailboxes"
					if left == 1 {
						noun = "mailbox"
					}
					writeErr(w, 403, fmt.Sprintf("You can connect at most %d more %s (limit: %d)", left, noun, s.a.S().MailboxesPerUser))
				}
				return
			}
		}
		tokID, err := s.a.Store.SaveMZPanelToken(r.Context(), u.ID, client.BaseURL(), strings.TrimSpace(in.Token))
		if err != nil {
			writeErr(w, 500, "Couldn't save the MZPanel token")
			return
		}
		restarted := map[int64]bool{}
		added := 0
		for _, item := range selected {
			m := store.Mailbox{
				OwnerID:        u.ID,
				Kind:           "mzpanel",
				Auth:           "token",
				Email:          item.email,
				Label:          item.name,
				Group:          store.NormalizeGroup(in.Group),
				Tags:           store.NormalizeTags(in.Tags),
				Host:           client.BaseURL(),
				Port:           0,
				Username:       item.email,
				Secret:         "",
				MZPanelTokenID: tokID,
				ServerID:       item.serverID,
				ServerName:     item.serverName,
			}
			id, err := s.a.Store.SaveMailbox(r.Context(), m)
			if err != nil {
				s.a.Store.PruneUnusedMZPanelTokens(r.Context())
				writeErr(w, 500, "Couldn't save the mailbox")
				return
			}
			s.a.Sync.Restart(id)
			restarted[id] = true
			added++
		}
		// Restart any other mailboxes sharing this token so rotated tokens take effect immediately.
		if siblings, err := s.a.Store.MailboxesByMZPanelToken(r.Context(), tokID); err == nil {
			for _, sb := range siblings {
				if !restarted[sb.ID] && sb.Active {
					s.a.Sync.Restart(sb.ID)
				}
			}
		}
		listFor(w, r, u, map[string]any{"added": added})
	}))

	owned := func(h func(http.ResponseWriter, *http.Request, *store.User, store.Mailbox)) http.HandlerFunc {
		return mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
			id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			m, err := s.a.Store.MailboxOf(r.Context(), u.ID, id)
			if err != nil {
				writeErr(w, 404, "No such mailbox")
				return
			}
			h(w, r, u, m)
		})
	}
	mux.HandleFunc("PATCH /api/me/mailboxes/{id}", owned(func(w http.ResponseWriter, r *http.Request, u *store.User, m store.Mailbox) {
		var in struct {
			Label  *string   `json:"label"`
			Group  *string   `json:"group"`
			Tags   *[]string `json:"tags"`
			Active *bool     `json:"active"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if in.Label != nil {
			s.a.Store.UpdateMailboxLabel(r.Context(), m.ID, *in.Label)
		}
		if in.Group != nil {
			s.a.Store.UpdateMailboxGroup(r.Context(), m.ID, *in.Group)
		}
		if in.Tags != nil {
			s.a.Store.UpdateMailboxTags(r.Context(), m.ID, *in.Tags)
		}
		if in.Active != nil {
			s.a.Store.UpdateMailboxActive(r.Context(), m.ID, *in.Active)
			s.a.Sync.Restart(m.ID)
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("POST /api/me/mailboxes/bulk-action", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			IDs    []int64  `json:"ids"`
			Action string   `json:"action"` // group | add_tags | remove_tags | set_tags | pause | resume | sync | delete
			Group  string   `json:"group"`
			Tags   []string `json:"tags"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if len(in.IDs) == 0 {
			writeErr(w, 400, "Select at least one mailbox")
			return
		}
		normTags := store.NormalizeTags(in.Tags)
		affected := 0
		seen := map[int64]bool{}
		for _, id := range in.IDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			m, err := s.a.Store.MailboxOf(r.Context(), u.ID, id)
			if err != nil {
				continue
			}
			switch in.Action {
			case "group":
				s.a.Store.UpdateMailboxGroup(r.Context(), m.ID, in.Group)
				affected++
			case "set_tags":
				s.a.Store.UpdateMailboxTags(r.Context(), m.ID, normTags)
				affected++
			case "add_tags":
				merged := append(append([]string{}, m.Tags...), normTags...)
				s.a.Store.UpdateMailboxTags(r.Context(), m.ID, merged)
				affected++
			case "remove_tags":
				kept := make([]string, 0, len(m.Tags))
				for _, t := range m.Tags {
					if !slices.Contains(normTags, t) {
						kept = append(kept, t)
					}
				}
				s.a.Store.UpdateMailboxTags(r.Context(), m.ID, kept)
				affected++
			case "pause":
				s.a.Store.UpdateMailboxActive(r.Context(), m.ID, false)
				s.a.Sync.Restart(m.ID)
				affected++
			case "resume":
				s.a.Store.UpdateMailboxActive(r.Context(), m.ID, true)
				s.a.Sync.Restart(m.ID)
				affected++
			case "sync":
				s.a.Sync.Wake(m.ID)
				affected++
			case "delete":
				if err := s.a.Store.DeleteMailbox(r.Context(), m.ID); err == nil {
					s.a.Sync.Restart(m.ID)
					affected++
				}
			default:
				writeErr(w, 400, "Unknown bulk action")
				return
			}
		}
		listFor(w, r, u, map[string]any{"affected": affected})
	}))
	mux.HandleFunc("POST /api/me/mailboxes/groups", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Name  string `json:"name"`
			Color string `json:"color"`
			Icon  string `json:"icon"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := s.a.Store.SaveMailboxGroup(r.Context(), u.ID, in.Name, in.Color, in.Icon); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("PATCH /api/me/mailboxes/groups", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			From  string `json:"from"`
			To    string `json:"to"`
			Color string `json:"color"`
			Icon  string `json:"icon"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		from := store.NormalizeGroup(in.From)
		to := store.NormalizeGroup(in.To)
		if from == "" {
			writeErr(w, 400, "Group name is required")
			return
		}
		s.a.Store.RenameMailboxGroup(r.Context(), u.ID, from, to)
		if to != "" && (in.Color != "" || in.Icon != "") {
			_ = s.a.Store.SaveMailboxGroup(r.Context(), u.ID, to, in.Color, in.Icon)
		}
		if u.PrivateDefault == "group:"+from {
			if to != "" {
				s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "group:"+to)
			} else {
				s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "all")
			}
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("DELETE /api/me/mailboxes/groups/{name}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		name := store.NormalizeGroup(r.PathValue("name"))
		if name == "" {
			writeErr(w, 400, "Group name is required")
			return
		}
		s.a.Store.DeleteMailboxGroup(r.Context(), u.ID, name)
		if u.PrivateDefault == "group:"+name {
			s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "all")
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("POST /api/me/mailboxes/tags", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		if err := s.a.Store.SaveMailboxTag(r.Context(), u.ID, in.Name, in.Color); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("PATCH /api/me/mailboxes/tags", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		var in struct {
			From  string `json:"from"`
			To    string `json:"to"`
			Color string `json:"color"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		fs := store.NormalizeTags([]string{in.From})
		if len(fs) == 0 {
			writeErr(w, 400, "Tag name is required")
			return
		}
		ts := store.NormalizeTags([]string{in.To})
		to := ""
		if len(ts) > 0 {
			to = ts[0]
		}
		s.a.Store.RenameMailboxTag(r.Context(), u.ID, fs[0], to, in.Color)
		if u.PrivateDefault == "tag:"+fs[0] {
			if to != "" {
				s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "tag:"+to)
			} else {
				s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "all")
			}
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("DELETE /api/me/mailboxes/tags/{name}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		ts := store.NormalizeTags([]string{r.PathValue("name")})
		if len(ts) == 0 {
			writeErr(w, 400, "Tag name is required")
			return
		}
		s.a.Store.DeleteMailboxTag(r.Context(), u.ID, ts[0])
		if u.PrivateDefault == "tag:"+ts[0] {
			s.a.Store.UpdateUserPrivateDefault(r.Context(), u.ID, "all")
		}
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("GET /api/me/inbox", mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		q := r.URL.Query()
		mbID, _ := strconv.ParseInt(q.Get("mailbox_id"), 10, 64)
		if mbID > 0 {
			if _, err := s.a.Store.MailboxOf(r.Context(), u.ID, mbID); err != nil {
				writeErr(w, 404, "No such mailbox")
				return
			}
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		f := store.UnifiedInboxFilter{
			MailboxID: mbID,
			Group:     q.Get("group"),
			Tag:       q.Get("tag"),
			Kind:      q.Get("kind"),
			Query:     q.Get("q"),
			HasCode:   q.Get("has_code") == "1" || q.Get("has_code") == "true",
			Limit:     limit,
		}
		list, err := s.a.Store.UnifiedInbox(r.Context(), u.ID, f)
		if err != nil {
			writeErr(w, 500, "Couldn't read your mailboxes")
			return
		}
		rt := s.a.S().Retention()
		for i := range list {
			list[i].ExpiresAt = rt.ExpiresAt(&list[i].Summary, i+1)
		}
		writeJSON(w, 200, map[string]any{
			"messages":        list,
			"ttl_seconds":     s.a.S().TTLMinutes * 60,
			"total_mailboxes": s.a.Store.MailboxCount(r.Context(), u.ID),
		})
	}))
	mux.HandleFunc("GET /api/me/inbox/wait", mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		q := r.URL.Query()
		mbID, _ := strconv.ParseInt(q.Get("mailbox_id"), 10, 64)
		if mbID > 0 {
			if _, err := s.a.Store.MailboxOf(r.Context(), u.ID, mbID); err != nil {
				writeErr(w, 404, "No such mailbox")
				return
			}
		}
		sec, _ := strconv.Atoi(q.Get("timeout"))
		if sec <= 0 {
			sec = 20
		}
		if sec > 30 {
			sec = 30
		}
		since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
		afterID := strings.TrimSpace(q.Get("after_id"))
		f := store.UnifiedInboxFilter{
			MailboxID: mbID,
			Group:     q.Get("group"),
			Tag:       q.Get("tag"),
			Kind:      q.Get("kind"),
			Query:     q.Get("q"),
			HasCode:   q.Get("has_code") == "1" || q.Get("has_code") == "true",
			Limit:     30,
		}
		filter := func() ([]store.UnifiedSummary, error) {
			list, err := s.a.Store.UnifiedInbox(r.Context(), u.ID, f)
			if err != nil {
				return nil, err
			}
			rt := s.a.S().Retention()
			out := []store.UnifiedSummary{}
			for i := range list {
				m := list[i]
				if afterID != "" && m.ID == afterID {
					break
				}
				if since > 0 && m.ReceivedAt <= since {
					continue
				}
				m.ExpiresAt = rt.ExpiresAt(&m.Summary, i+1)
				out = append(out, m)
			}
			return out, nil
		}
		ch, unsub := s.a.Wait.Subscribe(fmt.Sprintf("owner:%d", u.ID))
		defer unsub()
		timer := time.NewTimer(time.Duration(sec) * time.Second)
		defer timer.Stop()
		for {
			msgs, err := filter()
			if err != nil {
				writeErr(w, 500, "Couldn't read your mailboxes")
				return
			}
			if len(msgs) > 0 {
				writeJSON(w, 200, map[string]any{"messages": msgs, "timeout": false})
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
				writeJSON(w, 200, map[string]any{"messages": []store.UnifiedSummary{}, "timeout": true})
				return
			case <-ch:
			}
		}
	}))
	mux.HandleFunc("DELETE /api/me/mailboxes/{id}", owned(func(w http.ResponseWriter, r *http.Request, u *store.User, m store.Mailbox) {
		if err := s.a.Store.DeleteMailbox(r.Context(), m.ID); err != nil {
			writeErr(w, 500, "Couldn't remove the mailbox")
			return
		}
		s.a.Sync.Restart(m.ID)
		listFor(w, r, u, nil)
	}))
	mux.HandleFunc("POST /api/me/mailboxes/{id}/sync", owned(func(w http.ResponseWriter, _ *http.Request, _ *store.User, m store.Mailbox) {
		s.a.Sync.Wake(m.ID)
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))

	read := func(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
			id, _ := strconv.ParseInt(r.PathValue("mb"), 10, 64)
			if _, err := s.a.Store.MailboxOf(r.Context(), u.ID, id); err != nil {
				writeErr(w, 404, "No such mailbox")
				return
			}
			next(w, r, store.PrivateBox(id, ""))
		})
	}
	readOrKey := func(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return mineOrKey(func(w http.ResponseWriter, r *http.Request, u *store.User) {
			id, _ := strconv.ParseInt(r.PathValue("mb"), 10, 64)
			if _, err := s.a.Store.MailboxOf(r.Context(), u.ID, id); err != nil {
				writeErr(w, 404, "No such mailbox")
				return
			}
			next(w, r, store.PrivateBox(id, ""))
		})
	}
	mux.HandleFunc("GET /api/me/mailboxes/{mb}/inbox", readOrKey(s.inbox))
	mux.HandleFunc("GET /api/me/mailboxes/{mb}/msg/{id}", readOrKey(s.message))
	mux.HandleFunc("GET /api/me/mailboxes/{mb}/msg/{id}/raw", read(s.raw))
	mux.HandleFunc("GET /api/me/mailboxes/{mb}/msg/{id}/file/{n}", read(s.file))
	mux.HandleFunc("DELETE /api/me/mailboxes/{mb}/msg/{id}", read(s.remove))
	mux.HandleFunc("PUT /api/me/mailboxes/{mb}/msg/{id}/pin", read(s.pin(true)))
	mux.HandleFunc("DELETE /api/me/mailboxes/{mb}/msg/{id}/pin", read(s.pin(false)))

	mux.HandleFunc("GET /api/me/oauth/microsoft/start", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if s.a.Cfg.MSClientID == "" {
			writeErr(w, 400, "Microsoft sign-in isn't set up on this site; paste a token instead")
			return
		}
		writeJSON(w, 200, map[string]string{"url": s.a.OAuth.MSAuthURL(s.msRedirect(r), u.ID)})
	}))
	mux.HandleFunc("GET /admin/oauth/microsoft", func(w http.ResponseWriter, r *http.Request) {
		back := func(q string) { http.Redirect(w, r, "/account?"+q+"#mailboxes", http.StatusSeeOther) }
		if e := r.URL.Query().Get("error_description"); e != "" {
			back("oauth_error=" + url.QueryEscape(mailbox.FirstLine(e)))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		email, refresh, owner, err := s.a.OAuth.MSFinish(ctx, r.URL.Query().Get("state"), r.URL.Query().Get("code"))
		if err != nil {
			back("oauth_error=" + url.QueryEscape(err.Error()))
			return
		}
		u, err := s.a.Store.UserByID(ctx, owner)
		if err != nil || u.Status != "active" {
			back("oauth_error=" + url.QueryEscape("the account that started this sign-in is gone"))
			return
		}
		if _, ok := s.mailboxRoom(ctx, u); !ok && !s.a.Store.HasMailbox(ctx, u.ID, email) {
			back("oauth_error=" + url.QueryEscape("mailbox limit reached for your account"))
			return
		}
		p := mailboxPresets["outlook"]
		m := store.Mailbox{Kind: "outlook", Auth: "oauth", Email: email, Host: p.Host, Port: p.Port, Username: email, Secret: refresh, OwnerID: owner}
		id, err := s.a.Store.SaveMailbox(ctx, m)
		if err != nil {
			back("oauth_error=" + url.QueryEscape("couldn't save the mailbox"))
			return
		}
		s.a.Sync.Restart(id)
		back("connected=" + url.QueryEscape(email))
	})
}

func (s *Server) displayAddress(ctx context.Context, box string) string {
	rest, ok := strings.CutPrefix(box, "@m")
	if !ok {
		return box
	}
	idStr, alias, _ := strings.Cut(rest, ":")
	if alias != "" {
		return alias
	}
	id, _ := strconv.ParseInt(idStr, 10, 64)
	if m, err := s.a.Store.Mailbox(ctx, id); err == nil {
		return m.Email
	}
	return ""
}
