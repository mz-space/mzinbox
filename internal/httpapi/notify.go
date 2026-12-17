package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mzinbox/internal/notify"
	"mzinbox/internal/store"
)

const maxNotifyRulesPerUser = 20

func (s *Server) notifyRoutes(mux *http.ServeMux) {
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
	listFor := func(w http.ResponseWriter, r *http.Request, u *store.User) {
		rules, err := s.a.Store.NotifyRulesOf(r.Context(), u.ID)
		if err != nil {
			writeErr(w, 500, "Couldn't read notification rules")
			return
		}
		writeJSON(w, 200, map[string]any{"rules": rules, "max": maxNotifyRulesPerUser})
	}

	mux.HandleFunc("GET /api/me/notify", mine(listFor))

	mux.HandleFunc("POST /api/me/notify", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		existing, _ := s.a.Store.NotifyRulesOf(r.Context(), u.ID)
		if !u.IsAdmin() && len(existing) >= maxNotifyRulesPerUser {
			writeErr(w, 403, "Maximum notification rules reached ("+strconv.Itoa(maxNotifyRulesPerUser)+")")
			return
		}
		rule, ok := parseNotifyInput(w, r, u.ID, true)
		if !ok {
			return
		}
		if _, err := s.a.Store.SaveNotifyRule(r.Context(), rule); err != nil {
			writeErr(w, 500, "Couldn't save notification rule")
			return
		}
		listFor(w, r, u)
	}))

	mux.HandleFunc("PATCH /api/me/notify/{id}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeErr(w, 404, "No such rule")
			return
		}
		cur, err := s.a.Store.NotifyRuleOf(r.Context(), u.ID, id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "No such rule")
			return
		}
		var in notifyPayload
		if !readJSON(w, r, &in) {
			return
		}
		updated := cur
		if in.Name != nil {
			updated.Name = strings.TrimSpace(*in.Name)
		}
		if in.Enabled != nil {
			updated.Enabled = *in.Enabled
		}
		if in.Kind != nil && strings.TrimSpace(*in.Kind) != "" {
			updated.Kind = strings.ToLower(strings.TrimSpace(*in.Kind))
		}
		newTarget, hasTarget := buildNotifyTarget(updated.Kind, in)
		if hasTarget {
			if err := notify.ValidateTarget(updated.Kind, newTarget); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
			updated.Target = newTarget
		} else {
			updated.Target = ""
		}
		clearSec := false
		if in.Secret != nil {
			if strings.TrimSpace(*in.Secret) == "" {
				clearSec = true
			}
			updated.Secret = strings.TrimSpace(*in.Secret)
		} else {
			updated.Secret = ""
		}
		if in.ScopeType != nil {
			st := normalizeScopeType(*in.ScopeType)
			if st == "" {
				writeErr(w, 400, "Invalid scope")
				return
			}
			updated.ScopeType = st
		}
		if in.ScopeValue != nil {
			updated.ScopeValue = strings.TrimSpace(*in.ScopeValue)
		}
		if in.Trigger != nil {
			tr := normalizeTrigger(*in.Trigger)
			if tr == "" {
				writeErr(w, 400, "Invalid trigger")
				return
			}
			updated.Trigger = tr
		}
		if in.Keywords != nil {
			updated.Keywords = store.NormalizeKeywords(*in.Keywords)
		}
		if in.SenderFilter != nil {
			updated.SenderFilter = strings.TrimSpace(*in.SenderFilter)
		}
		if err := s.a.Store.UpdateNotifyRule(r.Context(), updated, clearSec); err != nil {
			writeErr(w, 500, "Couldn't update notification rule")
			return
		}
		listFor(w, r, u)
	}))

	mux.HandleFunc("DELETE /api/me/notify/{id}", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if !s.a.Store.DeleteNotifyRule(r.Context(), u.ID, id) {
			writeErr(w, 404, "No such rule")
			return
		}
		listFor(w, r, u)
	}))

	mux.HandleFunc("POST /api/me/notify/{id}/test", mine(func(w http.ResponseWriter, r *http.Request, u *store.User) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		rule, err := s.a.Store.NotifyRuleOf(r.Context(), u.ID, id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, 404, "No such rule")
			return
		}
		cctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		ev := notify.Event{
			OwnerID:    u.ID,
			Address:    u.Email,
			Group:      "Test",
			MessageID:  "test-" + store.RandHex(4),
			From:       "MZInbox <alerts@mzinbox.local>",
			Subject:    "Test notification from " + s.a.S().Brand,
			Snippet:    "Your push rule is connected. Sample verification code: 482910.",
			Code:       "482910",
			Link:       s.publicBase(r) + "/account",
			ReceivedAt: time.Now().Unix(),
			Brand:      s.a.S().Brand,
		}
		var hits []string
		if len(rule.Keywords) > 0 {
			hits = []string{rule.Keywords[0]}
		}
		if err := s.a.Notify.Send(cctx, rule, ev, hits); err != nil {
			s.a.Store.RecordNotifyResult(r.Context(), rule.ID, err.Error())
			writeErr(w, 400, "Test delivery failed: "+err.Error())
			return
		}
		s.a.Store.RecordNotifyResult(r.Context(), rule.ID, "")
		listFor(w, r, u)
	}))
}

type notifyPayload struct {
	Name         *string   `json:"name"`
	Kind         *string   `json:"kind"`
	Enabled      *bool     `json:"enabled"`
	URL          *string   `json:"url"`
	BotToken     *string   `json:"bot_token"`
	ChatID       *string   `json:"chat_id"`
	Secret       *string   `json:"secret"`
	ScopeType    *string   `json:"scope_type"`
	ScopeValue   *string   `json:"scope_value"`
	Trigger      *string   `json:"trigger"`
	Keywords     *[]string `json:"keywords"`
	SenderFilter *string   `json:"sender_filter"`
}

func buildNotifyTarget(kind string, in notifyPayload) (string, bool) {
	if kind == "telegram" {
		if in.BotToken == nil && in.ChatID == nil {
			return "", false
		}
		tok, cid := "", ""
		if in.BotToken != nil {
			tok = strings.TrimSpace(*in.BotToken)
		}
		if in.ChatID != nil {
			cid = strings.TrimSpace(*in.ChatID)
		}
		b, _ := json.Marshal(map[string]string{"bot_token": tok, "chat_id": cid})
		return string(b), true
	}
	if in.URL == nil || strings.TrimSpace(*in.URL) == "" {
		return "", false
	}
	return strings.TrimSpace(*in.URL), true
}

func normalizeScopeType(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "all":
		return "all"
	case "group", "tag", "mailbox", "addresses":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func normalizeTrigger(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "codes_or_keywords":
		return "codes_or_keywords"
	case "all", "codes", "keywords":
		return strings.ToLower(strings.TrimSpace(s))
	default:
		return ""
	}
}

func parseNotifyInput(w http.ResponseWriter, r *http.Request, ownerID int64, requireTarget bool) (store.NotifyRule, bool) {
	var in notifyPayload
	if !readJSON(w, r, &in) {
		return store.NotifyRule{}, false
	}
	kind := ""
	if in.Kind != nil {
		kind = strings.ToLower(strings.TrimSpace(*in.Kind))
	}
	target, hasTarget := buildNotifyTarget(kind, in)
	if requireTarget && !hasTarget {
		writeErr(w, 400, "Enter the destination credentials or webhook URL")
		return store.NotifyRule{}, false
	}
	if hasTarget {
		if err := notify.ValidateTarget(kind, target); err != nil {
			writeErr(w, 400, err.Error())
			return store.NotifyRule{}, false
		}
	}
	st := "all"
	if in.ScopeType != nil {
		if st = normalizeScopeType(*in.ScopeType); st == "" {
			writeErr(w, 400, "Invalid scope")
			return store.NotifyRule{}, false
		}
	}
	tr := "codes_or_keywords"
	if in.Trigger != nil {
		if tr = normalizeTrigger(*in.Trigger); tr == "" {
			writeErr(w, 400, "Invalid trigger")
			return store.NotifyRule{}, false
		}
	}
	name := ""
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if name == "" {
		name = strings.ToUpper(kind[:1]) + kind[1:]
	}
	if len(name) > 80 {
		name = name[:80]
	}
	en := true
	if in.Enabled != nil {
		en = *in.Enabled
	}
	var kw []string
	if in.Keywords != nil {
		kw = store.NormalizeKeywords(*in.Keywords)
	}
	sv, sf, sec := "", "", ""
	if in.ScopeValue != nil {
		sv = strings.TrimSpace(*in.ScopeValue)
	}
	if in.SenderFilter != nil {
		sf = strings.TrimSpace(*in.SenderFilter)
	}
	if in.Secret != nil {
		sec = strings.TrimSpace(*in.Secret)
	}
	return store.NotifyRule{
		OwnerID: ownerID, Name: name, Kind: kind, Enabled: en, Target: target, Secret: sec,
		ScopeType: st, ScopeValue: sv, Trigger: tr, Keywords: kw, SenderFilter: sf,
	}, true
}
