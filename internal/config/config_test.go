package config

import (
	"os"
	"testing"
	"time"
)

func TestRenameCompat(t *testing.T) {
	t.Setenv("MZTEMP_TTL", "2h")
	t.Setenv("MZINBOX_BRAND", "")
	t.Setenv("MZTEMP_BRAND", "Old")
	dir := t.TempDir()
	if p := legacyDB(dir + "/mzinbox.db"); p != dir+"/mzinbox.db" {
		t.Errorf("fresh install db = %s", p)
	}
	_ = os.WriteFile(dir+"/mztemp.db", nil, 0o600)
	if p := legacyDB(dir + "/mzinbox.db"); p != dir+"/mztemp.db" {
		t.Errorf("legacy db = %s", p)
	}
	c := Load()
	if c.TTL != 2*time.Hour || c.Brand != "Old" {
		t.Errorf("legacy env: ttl=%v brand=%q", c.TTL, c.Brand)
	}
	t.Setenv("MZINBOX_BRAND", "New")
	if c := Load(); c.Brand != "New" {
		t.Errorf("new env should win, got %q", c.Brand)
	}
}

func TestMZPanelPollInterval(t *testing.T) {
	t.Setenv("MZINBOX_MZPANEL_POLL", "")
	if got := Load().MZPanelPollInterval; got != 60*time.Second {
		t.Errorf("default poll = %v, want 60s", got)
	}
	t.Setenv("MZINBOX_MZPANEL_POLL", "2m")
	if got := Load().MZPanelPollInterval; got != 2*time.Minute {
		t.Errorf("custom poll = %v, want 2m", got)
	}
	t.Setenv("MZINBOX_MZPANEL_POLL", "1s")
	if got := Load().MZPanelPollInterval; got != 60*time.Second {
		t.Errorf("too-small poll = %v, want 60s fallback", got)
	}
}

func TestPublicIPConfig(t *testing.T) {
	t.Setenv("MZINBOX_PUBLIC_IP", "")
	t.Setenv("MZTEMP_PUBLIC_IP", "203.0.113.5")
	if got := Load().PublicIP; got != "203.0.113.5" {
		t.Errorf("legacy public ip = %q, want 203.0.113.5", got)
	}
	t.Setenv("MZINBOX_PUBLIC_IP", "198.51.100.7, 2001:db8::7")
	if got := Load().PublicIP; got != "198.51.100.7, 2001:db8::7" {
		t.Errorf("public ip = %q", got)
	}
}
