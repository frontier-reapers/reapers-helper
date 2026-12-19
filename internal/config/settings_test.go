package config

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestDefaultSettingsFollowConfigAndValidate(t *testing.T) {
	s := DefaultSettings(Config{PollInterval: 90 * time.Second, MinimizeToTray: false})
	if s.SitrepRefreshSeconds != 60 || s.SyncIntervalSeconds != 90 || s.MinimizeToTray {
		t.Fatalf("unexpected defaults: %+v", s)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if s.SyncInterval() != 90*time.Second || s.SitrepRefreshInterval() != time.Minute {
		t.Fatalf("interval helpers wrong: %+v", s)
	}
	for _, bad := range []Settings{
		{SitrepRefreshSeconds: 59, SyncIntervalSeconds: 45},
		{SitrepRefreshSeconds: 60, SyncIntervalSeconds: 14},
		{SitrepRefreshSeconds: 60, SyncIntervalSeconds: 601},
	} {
		if bad.Validate() == nil {
			t.Fatalf("expected %+v to be rejected", bad)
		}
	}
}

func TestPreferencesPersistSettingsAndWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	cfg := Config{PollInterval: 45 * time.Second, MinimizeToTray: true}

	if got := (Preferences{}).EffectiveSettings(cfg); !reflect.DeepEqual(got, DefaultSettings(cfg)) {
		t.Fatalf("missing settings should fall back to defaults, got %+v", got)
	}

	custom := Settings{SitrepRefreshSeconds: 120, SyncIntervalSeconds: 60, MinimizeToTray: false}
	prefs := Preferences{Settings: &custom, Window: &WindowState{X: -1200, Y: 40, Width: 900, Height: 700, Maximised: true}}
	if err := SavePreferences(path, prefs); err != nil {
		t.Fatal(err)
	}
	got := LoadPreferences(path)
	if !reflect.DeepEqual(got.EffectiveSettings(cfg), custom) || got.Window == nil || got.Window.X != -1200 || !got.Window.Maximised {
		t.Fatalf("round trip lost data: %+v", got)
	}

	invalid := Preferences{Settings: &Settings{SitrepRefreshSeconds: 0}}
	if !reflect.DeepEqual(invalid.EffectiveSettings(cfg), DefaultSettings(cfg)) {
		t.Fatalf("invalid stored settings must fall back to defaults")
	}
}

func TestWindowStateUsable(t *testing.T) {
	if !(WindowState{Width: 760, Height: 720}).Usable() || (WindowState{Width: 100, Height: 720}).Usable() || (WindowState{Width: 760, Height: 99999}).Usable() {
		t.Fatalf("Usable() bounds wrong")
	}
}
