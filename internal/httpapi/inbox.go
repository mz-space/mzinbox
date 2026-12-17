package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/app"
	"mzinbox/internal/mail"
	"mzinbox/internal/qr"
	"mzinbox/internal/store"
)

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	set := s.a.S()
	doms := s.a.PublicDomains()
	if def := s.a.DefaultDomain(); def != "" {
		sorted := []string{def}
		for _, d := range doms {
			if d != def {
				sorted = append(sorted, d)
			}
		}
		doms = sorted
	}
	writeJSON(w, 200, map[string]any{
		"brand": set.Brand, "domains": doms, "ttl_seconds": set.TTLMinutes * 60,
		"name_min": set.NameMin, "name_max": set.NameMax, "random_style": set.RandomStyle, "random_len": set.RandomLen,
		"footer": set.FooterText, "accent": set.Accent,
		"keep_latest": set.KeepLatest, "keep_days": set.KeepDays, "pin_max": set.PinMax, "pin_days": set.PinDays,
		"has_logo": s.a.Store.KV(r.Context(), "logo") != "", "locked": !s.unlocked(r) && s.requestKey(r) == nil,
		"limits": map[string]any{
			"anonymous": map[string]int{"new_per_hour": set.NewPerHour, "reads_per_min": set.ReadsPerMin},
			"account":   map[string]int{"new_per_hour": set.UserNewPerHour, "reads_per_min": set.UserReadsPerMin},
			"api_key":   map[string]int{"requests_per_min": set.UserKeyPerMin},
		},
	})
}

func (s *Server) allow(w http.ResponseWriter, r *http.Request, bucket string, perIP int, per time.Duration) bool {
	if k := s.requestKey(r); k != nil {
		if !s.a.Limit.Allow("key:"+k.ID, k.PerMin, time.Minute) {
			writeErr(w, 429, "API key rate limit reached ("+strconv.Itoa(k.PerMin)+"/min)")
			return false
		}
		return true
	}
	if !s.unlocked(r) {
		writeLocked(w)
		return false
	}
	if u := s.sessionUser(r); u != nil {
		set := s.a.S()
		max := set.UserReadsPerMin
		if bucket == "new" {
			max = set.UserNewPerHour
		}
		if !s.a.Limit.Allow(bucket+":u"+strconv.FormatInt(u.ID, 10), max, per) {
			writeErr(w, 429, "Your account's rate limit was reached, try again shortly")
			return false
		}
		return true
	}
	if !s.a.Limit.Allow(bucket+":"+s.clientIP(r), perIP, per) {
		if bucket == "new" {
			writeErr(w, 429, "Too many new addresses from your network, try again later")
		} else {
			writeErr(w, 429, "Too many requests, slow down")
		}
		return false
	}
	return true
}

func (s *Server) read(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allow(w, r, "read", s.a.S().ReadsPerMin, time.Minute) {
			return
		}
		name, dom := mail.SplitAddress(r.PathValue("address"))
		if dom == "" || !s.a.Accepts(dom) || !mail.ValidLocal(name) {
			writeErr(w, 404, "Unknown address")
			return
		}
		addr := name + "@" + dom
		if o := s.a.Store.PrivateOwner(r.Context(), addr); o != 0 && o != s.requesterID(r) {
			writeErr(w, 404, "Unknown address")
			return
		}
		next(w, r, addr)
	}
}

func (s *Server) newAddress(w http.ResponseWriter, r *http.Request) {
	set := s.a.S()
	ip := s.clientIP(r)
	if !s.allow(w, r, "new", set.NewPerHour, time.Hour) {
		return
	}
	var in struct {
		Domain, Name string
		Private      bool
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	name, pasted := mail.SplitAddress(in.Name)
	dom := strings.ToLower(strings.TrimSpace(in.Domain))
	if pasted != "" {
		dom = pasted
	}
	if dom == "" {
		dom = s.a.DefaultDomain()
	}
	if !s.a.Accepts(dom) {
		writeErr(w, 400, "That domain isn't offered here")
		return
	}
	if name == "" {
		name = s.freshName(r, set)
	} else {
		switch mail.CheckName(name, set.NameRules()) {
		case mail.ErrNameLength:
			writeErr(w, 400, "Use "+strconv.Itoa(set.NameMin)+"–"+strconv.Itoa(set.NameMax)+" characters")
			return
		case mail.ErrNameChars:
			writeErr(w, 400, "Use letters, digits, dots, dashes or underscores")
			return
		case mail.ErrNameReserved:
			writeErr(w, 400, "That name is reserved, pick another")
			return
		}
	}
	addr := name + "@" + dom
	uid := s.requesterID(r)
	if o := s.a.Store.PrivateOwner(r.Context(), addr); o != 0 && o != uid {
		writeErr(w, 409, "That address is taken, pick another")
		return
	}
	mine := uid != 0 && s.a.Store.InHistory(r.Context(), uid, addr)
	if set.ReuseDays > 0 && !mine && s.a.Store.UsedByOther(r.Context(), addr, ip, set.ReuseDays) {
		writeErr(w, 409, "Someone used that address recently, pick another")
		return
	}
	s.a.Store.LogAddress(r.Context(), addr, ip)
	if in.Private && uid == 0 {
		writeErr(w, 401, "Private addresses need an account: sign in or send a personal API key")
		return
	}
	private := false
	if uid != 0 {
		s.a.Store.RememberAddress(r.Context(), uid, addr)
		if in.Private {
			u, _ := s.a.Store.UserByID(r.Context(), uid)
			if u == nil {
				writeErr(w, 401, "Sign in again")
				return
			}
			if code, msg := s.setPrivate(r.Context(), u, addr, true); code != 0 {
				writeErr(w, code, msg)
				return
			}
		}
		private = s.a.Store.PrivateOwner(r.Context(), addr) == uid
	}
	s.a.Store.Bump(r.Context(), store.StatCreated, 1)
	writeJSON(w, 200, map[string]any{"address": addr, "ttl_seconds": set.TTLMinutes * 60, "private": private})
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request, addr string) {
	list, err := s.a.Store.Inbox(r.Context(), addr)
	if err != nil {
		slog.Error("inbox", "err", err)
		writeErr(w, 500, "Couldn't read the inbox")
		return
	}
	rt := s.a.S().Retention()
	for i := range list {
		list[i].ExpiresAt = rt.ExpiresAt(&list[i], i+1)
	}
	writeJSON(w, 200, map[string]any{"address": s.displayAddress(r.Context(), addr), "messages": list, "ttl_seconds": s.a.S().TTLMinutes * 60})
}

// waitInbox long-polls for a new message on addr (woken instantly by WaitBroker).
// Query params: timeout (1..30s, default 20), since (unix sec), after_id, has_code=1.
func (s *Server) waitInbox(w http.ResponseWriter, r *http.Request, addr string) {
	q := r.URL.Query()
	sec, _ := strconv.Atoi(q.Get("timeout"))
	if sec <= 0 {
		sec = 20
	}
	if sec > 30 {
		sec = 30
	}
	since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
	afterID := strings.TrimSpace(q.Get("after_id"))
	hasCode := q.Get("has_code") == "1" || q.Get("has_code") == "true"

	filter := func() ([]store.Summary, error) {
		list, err := s.a.Store.Inbox(r.Context(), addr)
		if err != nil {
			return nil, err
		}
		rt := s.a.S().Retention()
		out := []store.Summary{}
		for i := range list {
			m := list[i]
			if afterID != "" && m.ID == afterID {
				break
			}
			if since > 0 && m.ReceivedAt <= since {
				continue
			}
			if hasCode && m.Code == "" && m.Link == "" {
				continue
			}
			m.ExpiresAt = rt.ExpiresAt(&m, i+1)
			out = append(out, m)
		}
		return out, nil
	}

	// Subscribe BEFORE first check so no concurrent delivery can be missed.
	ch, unsub := s.a.Wait.Subscribe("addr:" + strings.ToLower(addr))
	defer unsub()

	timer := time.NewTimer(time.Duration(sec) * time.Second)
	defer timer.Stop()

	for {
		msgs, err := filter()
		if err != nil {
			writeErr(w, 500, "Couldn't read the inbox")
			return
		}
		if len(msgs) > 0 {
			writeJSON(w, 200, map[string]any{"address": s.displayAddress(r.Context(), addr), "messages": msgs, "timeout": false})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			writeJSON(w, 200, map[string]any{"address": s.displayAddress(r.Context(), addr), "messages": []store.Summary{}, "timeout": true})
			return
		case <-ch:
		}
	}
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, addr string) *store.Message {
	m, err := s.a.Store.Get(r.Context(), addr, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, 404, "Message not found (it may have expired)")
		return nil
	}
	if err != nil {
		writeErr(w, 500, "Couldn't read the message")
		return nil
	}
	return m
}

func (s *Server) message(w http.ResponseWriter, r *http.Request, addr string) {
	m := s.get(w, r, addr)
	if m == nil {
		return
	}
	for i := range m.Files {
		m.Files[i].Blocked = !s.a.AttachmentAllowed(m.Files[i].Name)
	}
	m.ExpiresAt = s.a.S().Retention().ExpiresAt(&m.Summary, s.a.Store.Rank(r.Context(), addr, m.ReceivedAt))
	writeJSON(w, 200, m)
}

func (s *Server) raw(w http.ResponseWriter, r *http.Request, addr string) {
	m := s.get(w, r, addr)
	if m == nil {
		return
	}
	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("Content-Disposition", `attachment; filename="`+m.ID+`.eml"`)
	_, _ = w.Write(m.Raw)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request, addr string) {
	m := s.get(w, r, addr)
	if m == nil {
		return
	}
	n, _ := strconv.Atoi(r.PathValue("n"))
	a, data, ok := mail.AttachmentData(m.Raw, n)
	if !ok {
		writeErr(w, 404, "No such attachment")
		return
	}
	if !s.a.AttachmentAllowed(a.Name) {
		writeErr(w, 403, "This file type isn't allowed here")
		return
	}
	if r.URL.Query().Get("preview") == "1" {
		ct := http.DetectContentType(data)
		switch ct {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			writeErr(w, 415, "No preview for this file")
			return
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("Content-Disposition", "inline")
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Name}))
	_, _ = w.Write(data)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request, addr string) {
	ok, err := s.a.Store.Delete(r.Context(), addr, r.PathValue("id"))
	if err != nil {
		writeErr(w, 500, "Couldn't delete")
		return
	}
	if !ok {
		writeErr(w, 404, "Message not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) pin(on bool) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, addr string) {
		limit := s.a.S().PinMax
		if on && limit == 0 {
			writeErr(w, 403, "Keeping messages is turned off on this site")
			return
		}
		switch err := s.a.Store.Pin(r.Context(), addr, r.PathValue("id"), on, limit); {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, 404, "Message not found")
		case errors.Is(err, store.ErrPinLimit):
			writeErr(w, 409, "You can keep at most "+strconv.Itoa(limit)+" messages in one inbox. Unpin one first.")
		case err != nil:
			writeErr(w, 500, "Couldn't update the message")
		default:
			writeJSON(w, 200, map[string]bool{"ok": true, "pinned": on})
		}
	}
}

func (s *Server) qr(w http.ResponseWriter, r *http.Request, addr string) {
	svg, err := qr.SVG(s.publicURL(r) + "/#" + addr)
	if err != nil {
		writeErr(w, 500, "Couldn't draw the QR code")
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(svg))
}

func (s *Server) freshName(r *http.Request, set *app.Settings) string {
	var n string
	rules := set.NameRules()
	for i := 0; i < 8; i++ {
		n = mail.RandomName(rules)
		if !s.a.Store.NameInUse(r.Context(), n, 7*24*time.Hour) {
			break
		}
	}
	return n
}

func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "suggest", 120, time.Minute) {
		return
	}
	writeJSON(w, 200, map[string]string{"name": s.freshName(r, s.a.S())})
}
