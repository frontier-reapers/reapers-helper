package config

import (
	"testing"
	"time"
)

func TestLoadFromDefaults(t *testing.T) {
	cfg, err := LoadFrom(func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Origin != DefaultOrigin {
		t.Fatalf("origin = %q, want %q", cfg.Origin, DefaultOrigin)
	}
	if cfg.GhostScopes != "observe" {
		t.Fatalf("scopes = %q, want observe", cfg.GhostScopes)
	}
	if cfg.PollInterval != DefaultPollInterval {
		t.Fatalf("poll = %v, want %v", cfg.PollInterval, DefaultPollInterval)
	}
	if !cfg.AutoUpdate {
		t.Fatalf("AutoUpdate = false, want true")
	}
	if cfg.UpdateCheckInterval != DefaultUpdateCheckInterval {
		t.Fatalf("UpdateCheckInterval = %v, want %v", cfg.UpdateCheckInterval, DefaultUpdateCheckInterval)
	}
	if cfg.UpdateRepo != DefaultUpdateRepo {
		t.Fatalf("UpdateRepo = %q, want %q", cfg.UpdateRepo, DefaultUpdateRepo)
	}
	if !cfg.MinimizeToTray {
		t.Fatalf("MinimizeToTray = false, want true")
	}
}

func TestValidateOrigin(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"https://arsenal.reapers.win", "https://arsenal.reapers.win", false},
		{"https://arsenal.reapers.win/", "https://arsenal.reapers.win", false},
		{"http://127.0.0.1:5173", "http://127.0.0.1:5173", false},
		{"http://localhost:8787", "http://localhost:8787", false},
		{"http://[::1]:5173", "http://[::1]:5173", false},
		{"http://arsenal.reapers.win", "", true},
		{"https://arsenal.reapers.win/api", "", true},
		{"https://user:pass@arsenal.reapers.win", "", true},
		{"ftp://arsenal.reapers.win", "", true},
		{"not-a-url", "", true},
	}
	for _, tc := range cases {
		got, err := ValidateOrigin(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateOrigin(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ValidateOrigin(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLoadFromOverrides(t *testing.T) {
	env := map[string]string{
		EnvOrigin:                "http://127.0.0.1:5173",
		EnvPollSeconds:           "5", // clamped to MinPollInterval
		EnvClientCheckSeconds:    "20",
		EnvServer:                "Liminality",
		EnvGhostCLI:              "/custom/ghostprotocol",
		EnvAutoUpdate:            "false",
		EnvUpdateIntervalSeconds: "60", // clamped to MinUpdateCheckInterval (4h)
		EnvUpdateRepo:            "example-org/reapers-helper",
		EnvMinimizeToTray:        "false",
	}
	cfg, err := LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Origin != "http://127.0.0.1:5173" {
		t.Fatalf("origin = %q", cfg.Origin)
	}
	if cfg.PollInterval != MinPollInterval {
		t.Fatalf("poll = %v, want clamped %v", cfg.PollInterval, MinPollInterval)
	}
	if cfg.ClientCheckInterval != 20*time.Second {
		t.Fatalf("clientCheck = %v, want 20s", cfg.ClientCheckInterval)
	}
	if cfg.Server != "liminality" || cfg.GhostCLI != "/custom/ghostprotocol" {
		t.Fatalf("unexpected server/cli: %+v", cfg)
	}
	if cfg.AutoUpdate {
		t.Fatalf("AutoUpdate = true, want false")
	}
	if cfg.UpdateCheckInterval != MinUpdateCheckInterval {
		t.Fatalf("UpdateCheckInterval = %v, want clamped %v", cfg.UpdateCheckInterval, MinUpdateCheckInterval)
	}
	if cfg.UpdateRepo != "example-org/reapers-helper" {
		t.Fatalf("UpdateRepo = %q", cfg.UpdateRepo)
	}
	if cfg.MinimizeToTray {
		t.Fatalf("MinimizeToTray = true, want false")
	}
}

func TestValidateUpdateRepoAndAutoUpdateErrors(t *testing.T) {
	badRepos := []string{"", "noslash", "a/b/c", "../repo", "owner/..", "owner/repo?x=1", "owner/repo name"}
	for _, r := range badRepos {
		if _, err := ValidateUpdateRepo(r); err == nil {
			t.Errorf("ValidateUpdateRepo(%q) succeeded, want error", r)
		}
	}
	if _, err := LoadFrom(func(k string) string {
		if k == EnvAutoUpdate {
			return "maybe"
		}
		return ""
	}); err == nil {
		t.Fatalf("expected error for invalid %s", EnvAutoUpdate)
	}
	if _, err := LoadFrom(func(k string) string {
		if k == EnvMinimizeToTray {
			return "maybe"
		}
		return ""
	}); err == nil {
		t.Fatalf("expected error for invalid %s", EnvMinimizeToTray)
	}
}
