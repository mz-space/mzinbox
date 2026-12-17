package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/store"
)

const maxShareLinksPerUser = 50

func (s *Server) shareRoutes(mux *http.ServeMux) {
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
	enrich := func(r *http.Request, list []store.ShareLink) []map[string]any {
		base := s.publicURL(r)
		out := make([]map[string]any, len(list))
		for i, sh := range list {
			out[i] = map[string]any{
				"id": sh.ID, "label": sh.Label, "scope_type": sh.ScopeType, "scope_value": sh.ScopeValue,
				"mode": sh.Mode, "expires_at": sh.ExpiresAt, "max_views": sh.MaxViews, "views": sh.Views,
				"last_viewed_at": sh.LastViewedAt, "created_at": sh.CreatedAt, "status": sh.Status,
				"url": base + "/s/" + sh.Token,
			}
		}
		return out
	}
	listFor := func(w http.ResponseWriter, r *http.Request, u *store.User) {
		list, err := s.a.Store.ShareLinksOf(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't read share links")
			return
		}
		writeJSON(w, 200, map[string]any{"shares": enrich(r, list), "max": maxShareLinksPerUser})
	}

	mux.HandleFunc("GET /api/me/shares", mine(listFor))

	mux.HandleFunc("POST /api/me/shares", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		existing, _ := s.a.Store.ShareLinksOf(r.Context(), u.ID)
		if !u.IsAdmin() && len(existing) >= maxShareLinksPerUser {
			writeErr(w, 403, "Maximum share links reached ("+strconv.Itoa(maxShareLinksPerUser)+")")
			return
		}
		var in struct {
			Label      string `json:"label"`
			ScopeType  string `json:"scope_type"`
			ScopeValue string `json:"scope_value"`
			Mode       string `json:"mode"`
			TTLMinutes int    `json:"ttl_minutes"`
			MaxViews   int    `json:"max_views"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		st := strings.ToLower(strings.TrimSpace(in.ScopeType))
		sv := strings.TrimSpace(in.ScopeValue)
		switch st {
		case "mailbox":
			id, err := strconv.ParseInt(sv, 10, 64)
			if err != nil || id <= 0 {
				writeErr(w, 400, "Pick a valid mailbox")
				return
			}
			if _, err := s.a.Store.MailboxOf(r.Context(), u.ID, id); err != nil {
				writeErr(w, 404, "Mailbox not found")
				return
			}
			sv = strconv.FormatInt(id, 10)
		case "group":
			if sv == "" {
				writeErr(w, 400, "Pick a group")
				return
			}
		case "tag":
			sv = strings.ToLower(strings.TrimPrefix(sv, "#"))
			if sv == "" {
				writeErr(w, 400, "Pick a tag")
				return
			}
		case "address":
			sv = strings.ToLower(sv)
			if sv == "" || !s.a.Store.InHistory(r.Context(), u.ID, sv) {
				writeErr(w, 404, "Address not found in your account")
				return
			}
		default:
			writeErr(w, 400, "Invalid share scope")
			return
		}
		mode := strings.ToLower(strings.TrimSpace(in.Mode))
		if mode == "" {
			mode = "otp_only"
		}
		if mode != "otp_only" && mode != "full" {
			writeErr(w, 400, "Mode must be otp_only or full")
			return
		}
		ttlMin := in.TTLMinutes
		if ttlMin <= 0 {
			ttlMin = 60
		}
		if ttlMin < 5 {
			ttlMin = 5
		}
		if ttlMin > 60*24*90 {
			ttlMin = 60 * 24 * 90
		}
		maxViews := in.MaxViews
		if maxViews < 0 {
			maxViews = 0
		}
		if maxViews > 10000 {
			maxViews = 10000
		}
		label := strings.TrimSpace(in.Label)
		if len(label) > 80 {
			label = label[:80]
		}
		created, err := s.a.Store.CreateShareLink(r.Context(), store.ShareLink{
			OwnerID:    u.ID,
			Label:      label,
			ScopeType:  st,
			ScopeValue: sv,
			Mode:       mode,
			ExpiresAt:  time.Now().Add(time.Duration(ttlMin) * time.Minute).Unix(),
			MaxViews:   maxViews,
		})
		if err != nil {
			writeErr(w, 500, "Couldn't create share link")
			return
		}
		list, _ := s.a.Store.ShareLinksOf(r.Context(), u.ID)
		writeJSON(w, 200, map[string]any{
			"created": map[string]any{
				"id": created.ID, "url": s.publicURL(r) + "/s/" + created.Token,
				"expires_at": created.ExpiresAt, "max_views": created.MaxViews, "mode": created.Mode,
			},
			"shares": enrich(r, list),
		})
	}))

	mux.HandleFunc("DELETE /api/me/shares/{id}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if !s.a.Store.DeleteShareLink(r.Context(), u.ID, r.PathValue("id")) {
			writeErr(w, 404, "No such share link")
			return
		}
		listFor(w, r, u)
	}))

	// ── Public read-only share endpoints (no login required) ──────────────
	resolveShare := func(w http.ResponseWriter, r *http.Request, consumeView bool) (store.ShareLink, bool) {
		if !s.a.Limit.Allow("share:"+s.clientIP(r), max(60, s.a.S().ReadsPerMin), time.Minute) {
			writeErr(w, 429, "Too many requests, slow down")
			return store.ShareLink{}, false
		}
		tok := strings.TrimSpace(r.PathValue("token"))
		if len(tok) < 16 {
			writeErr(w, 404, "Share link not found")
			return store.ShareLink{}, false
		}
		sh, err := s.a.Store.ShareLinkByToken(r.Context(), tok)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "Share link not found")
			return store.ShareLink{}, false
		}
		if err != nil {
			writeErr(w, 500, "Couldn't load share link")
			return store.ShareLink{}, false
		}
		if sh.Status != "active" {
			writeErr(w, 410, "This share link has expired or been revoked")
			return store.ShareLink{}, false
		}
		if consumeView {
			if !s.a.Store.ConsumeShareView(r.Context(), sh.ID) {
				writeErr(w, 410, "This share link has reached its view limit or expired")
				return store.ShareLink{}, false
			}
			sh.Views++
		}
		return sh, true
	}

	mux.HandleFunc("GET /api/share/{token}", func(w http.ResponseWriter, r *http.Request) {
		isPoll := r.URL.Query().Get("poll") == "1"
		sh, ok := resolveShare(w, r, !isPoll)
		if !ok {
			return
		}
		msgs, title, err := s.shareMessages(r, sh)
		if err != nil {
			writeErr(w, 500, "Couldn't load shared messages")
			return
		}
		writeJSON(w, 200, map[string]any{
			"share": map[string]any{
				"label":      sh.Label,
				"title":      title,
				"scope_type": sh.ScopeType,
				"mode":       sh.Mode,
				"expires_at": sh.ExpiresAt,
				"max_views":  sh.MaxViews,
				"views":      sh.Views,
			},
			"messages": msgs,
		})
	})

	mux.HandleFunc("GET /api/share/{token}/msg/{id}", func(w http.ResponseWriter, r *http.Request) {
		sh, ok := resolveShare(w, r, false)
		if !ok {
			return
		}
		if sh.Mode != "full" {
			writeErr(w, 403, "This share link is OTP-only — full message bodies are hidden")
			return
		}
		msgID := r.PathValue("id")
		m, err := s.shareMessageDetail(r, sh, msgID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "Message not found")
			return
		}
		if err != nil {
			writeErr(w, 500, "Couldn't load message")
			return
		}
		for i := range m.Files {
			m.Files[i].Blocked = true // downloads disabled on read-only shares
		}
		writeJSON(w, 200, m)
	})
}

func (s *Server) shareMessages(r *http.Request, sh store.ShareLink) ([]map[string]any, string, error) {
	ctx := r.Context()
	out := []map[string]any{}
	var title string

	switch sh.ScopeType {
	case "address":
		title = sh.ScopeValue
		list, err := s.a.Store.Inbox(ctx, sh.ScopeValue)
		if err != nil {
			return nil, "", err
		}
		for _, m := range list {
			out = append(out, formatSharedSummary(sh.Mode, m, sh.ScopeValue, ""))
		}
	default:
		f := store.UnifiedInboxFilter{Limit: 60}
		switch sh.ScopeType {
		case "mailbox":
			id, _ := strconv.ParseInt(sh.ScopeValue, 10, 64)
			f.MailboxID = id
			if mb, err := s.a.Store.MailboxOf(ctx, sh.OwnerID, id); err == nil {
				title = mb.Email
				if mb.Label != "" {
					title = mb.Label + " (" + mb.Email + ")"
				}
			}
		case "group":
			f.Group = sh.ScopeValue
			title = "Group: " + sh.ScopeValue
		case "tag":
			f.Tag = sh.ScopeValue
			title = "#" + sh.ScopeValue
		}
		list, err := s.a.Store.UnifiedInbox(ctx, sh.OwnerID, f)
		if err != nil {
			return nil, "", err
		}
		for _, m := range list {
			out = append(out, formatSharedSummary(sh.Mode, m.Summary, m.MailboxEmail, m.MailboxLabel))
		}
	}
	if sh.Label != "" {
		title = sh.Label
	}
	return out, title, nil
}

func formatSharedSummary(mode string, m store.Summary, boxEmail, boxLabel string) map[string]any {
	row := map[string]any{
		"id":          m.ID,
		"from":        m.From,
		"subject":     m.Subject,
		"received_at": m.ReceivedAt,
		"code":        m.Code,
		"link":        m.Link,
		"to":          boxEmail,
		"label":       boxLabel,
	}
	if mode == "full" {
		row["snippet"] = m.Snippet
		row["has_html"] = m.HasHTML
		row["attachments"] = m.Attachments
	}
	return row
}

func (s *Server) shareMessageDetail(r *http.Request, sh store.ShareLink, msgID string) (*store.Message, error) {
	ctx := r.Context()
	if sh.ScopeType == "address" {
		return s.a.Store.Get(ctx, sh.ScopeValue, msgID)
	}
	// Resolve allowed mailboxes for this share scope so a token can NEVER read outside its scope.
	mbs, err := s.a.Store.MailboxesOf(ctx, sh.OwnerID)
	if err != nil {
		return nil, err
	}
	for _, mb := range mbs {
		matched := false
		switch sh.ScopeType {
		case "mailbox":
			id, _ := strconv.ParseInt(sh.ScopeValue, 10, 64)
			matched = mb.ID == id
		case "group":
			matched = strings.EqualFold(mb.Group, sh.ScopeValue)
		case "tag":
			for _, tg := range mb.Tags {
				if strings.EqualFold(tg, sh.ScopeValue) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		if m, err := s.a.Store.Get(ctx, store.PrivateBox(mb.ID, ""), msgID); err == nil {
			return m, nil
		}
	}
	return nil, store.ErrNotFound
}
