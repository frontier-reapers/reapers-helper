package config

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestDefaultSettingsFollowConfigAndValidate(t *testing.T) {
	s := DefaultSettings(Config{PollInterval: 90 * time.Second, MinimizeToTray: false})
	if !s.FitPromptEnabled || s.FitCheckMinutes != 10 || s.SitrepRefreshSeconds != 60 || s.SyncIntervalSeconds != 90 || s.MinimizeToTray {
		t.Fatalf("unexpected defaults: %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if s.FitCheckInterval() != 10*time.Minute || s.SyncInterval() != 90*time.Second || s.SitrepRefreshInterval() != time.Minute {
		t.Fatalf("interval helpers wrong: %+v", s)
	}
	for _, bad := range []Settings{
		{FitCheckMinutes: 0, SitrepRefreshSeconds: 60, SyncIntervalSeconds: 45},
		{FitCheckMinutes: 241, SitrepRefreshSeconds: 60, SyncIntervalSeconds: 45},
		{FitCheckMinutes: 10, SitrepRefreshSeconds: 59, SyncIntervalSeconds: 45},
		{FitCheckMinutes: 10, SitrepRefreshSeconds: 60, SyncIntervalSeconds: 14},
		{FitCheckMinutes: 10, SitrepRefreshSeconds: 60, SyncIntervalSeconds: 601},
	} {
		if bad.Validate() == nil {
			t.Fatalf("expected %+v to be rejected", bad)
		}
	}
}

func TestPreferencesPersistSettingsWindowAndDismissedFits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	cfg := Config{PollInterval: 45 * time.Second, MinimizeToTray: true}

	if got := (Preferences{}).EffectiveSettings(cfg); !reflect.DeepEqual(got, DefaultSettings(cfg)) {
		t.Fatalf("missing settings should fall back to defaults, got %+v", got)
	}

	custom := Settings{FitPromptEnabled: false, FitCheckMinutes: 30, SitrepRefreshSeconds: 120, SyncIntervalSeconds: 60, MinimizeToTray: false}
	prefs := Preferences{Settings: &custom, Window: &WindowState{X: -1200, Y: 40, Width: 900, Height: 700, Maximised: true}}
	prefs.DismissFit("abc")
	prefs.DismissFit("abc")
	if err := SavePreferences(path, prefs); err != nil {
		t.Fatal(err)
	}
	got := LoadPreferences(path)
	if !reflect.DeepEqual(got.EffectiveSettings(cfg), custom) || got.Window == nil || got.Window.X != -1200 || !got.Window.Maximised {
		t.Fatalf("round trip lost data: %+v", got)
	}
	if !got.IsFitDismissed("abc") || len(got.DismissedFits) != 1 || got.IsFitDismissed("zzz") {
		t.Fatalf("dismissed fits wrong: %+v", got.DismissedFits)
	}

	invalid := Preferences{Settings: &Settings{FitCheckMinutes: 0}}
	if !reflect.DeepEqual(invalid.EffectiveSettings(cfg), DefaultSettings(cfg)) {
		t.Fatalf("invalid stored settings must fall back to defaults")
	}
}

func TestDismissedFitsAreBounded(t *testing.T) {
	var p Preferences
	for i := 0; i < MaxDismissedFits+5; i++ {
		p.DismissFit(string(rune('a'+i%26)) + string(rune('A'+i/26)))
	}
	if len(p.DismissedFits) != MaxDismissedFits {
		t.Fatalf("len = %d, want %d", len(p.DismissedFits), MaxDismissedFits)
	}
	if p.IsFitDismissed("aA") {
		t.Fatalf("oldest entry should have been evicted")
	}
}

func TestWindowStateUsable(t *testing.T) {
	if !(WindowState{Width: 760, Height: 720}).Usable() || (WindowState{Width: 100, Height: 720}).Usable() || (WindowState{Width: 760, Height: 99999}).Usable() {
		t.Fatalf("Usable() bounds wrong")
	}
}
