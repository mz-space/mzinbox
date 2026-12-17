package app

import (
	"context"
	"errors"
	"strings"

	"mzinbox/internal/store"
)

// Domain CRUD errors surfaced to the admin UI.
var (
	ErrExists     = errors.New("that domain is already listed")
	ErrLastDomain = errors.New("keep at least one active public domain")
)

// ReloadDomains refreshes the in-memory domain list from SQLite.
func (a *App) ReloadDomains(ctx context.Context) error {
	list, err := a.Store.Domains(ctx)
	if err != nil {
		return err
	}
	a.domains.Store(&list)
	return nil
}

// Domains returns all configured domains.
func (a *App) Domains() []store.Domain { return *a.domains.Load() }

// Accepts reports whether domain is active and accepts inbound mail.
func (a *App) Accepts(domain string) bool {
	domain = strings.ToLower(domain)
	for _, d := range a.Domains() {
		if d.Active && d.Name == domain {
			return true
		}
	}
	return false
}

// PublicDomains returns active, public domain names with the default first.
func (a *App) PublicDomains() []string {
	out := []string{}
	for _, d := range a.Domains() {
		if d.Active && d.Public {
			out = append(out, d.Name)
		}
	}
	return out
}

// DefaultDomain returns the default public domain (or the first active public domain).
func (a *App) DefaultDomain() string {
	var first string
	for _, d := range a.Domains() {
		if !d.Active {
			continue
		}
		if d.Default && d.Public {
			return d.Name
		}
		if first == "" && d.Public {
			first = d.Name
		}
	}
	return first
}

// AddDomain inserts a new active domain.
func (a *App) AddDomain(ctx context.Context, name string, public bool) error {
	inserted, err := a.Store.InsertDomain(ctx, name, public, false)
	if err != nil {
		return err
	}
	if !inserted {
		return ErrExists
	}
	return a.ReloadDomains(ctx)
}

// UpdateDomain updates active/public/default flags on an existing domain.
func (a *App) UpdateDomain(ctx context.Context, name string, active, public, def *bool) error {
	cur := map[string]store.Domain{}
	for _, d := range a.Domains() {
		cur[d.Name] = d
	}
	d, ok := cur[name]
	if !ok {
		return store.ErrNotFound
	}
	if active != nil {
		d.Active = *active
	}
	if public != nil {
		d.Public = *public
	}
	if def != nil {
		d.Default = *def
	}
	cur[name] = d
	if !hasPublic(cur) {
		return ErrLastDomain
	}
	if err := a.Store.UpdateDomainFlags(ctx, name, d.Active, d.Public, d.Default); err != nil {
		return err
	}
	return a.ReloadDomains(ctx)
}

// SetDomainVia updates how a domain receives mail ("mx" or "cloudflare") and its token ID.
func (a *App) SetDomainVia(ctx context.Context, name, via string, tokenID int64) error {
	if err := a.Store.SetDomainVia(ctx, name, via, tokenID); err != nil {
		return err
	}
	return a.ReloadDomains(ctx)
}

// DeleteDomain removes a domain while preserving at least one active public domain.
func (a *App) DeleteDomain(ctx context.Context, name string) error {
	cur := map[string]store.Domain{}
	for _, d := range a.Domains() {
		cur[d.Name] = d
	}
	if _, ok := cur[name]; !ok {
		return store.ErrNotFound
	}
	delete(cur, name)
	if !hasPublic(cur) {
		return ErrLastDomain
	}
	if err := a.Store.DeleteDomainRow(ctx, name); err != nil {
		return err
	}
	return a.ReloadDomains(ctx)
}

func hasPublic(m map[string]store.Domain) bool {
	for _, d := range m {
		if d.Active && d.Public {
			return true
		}
	}
	return false
}
