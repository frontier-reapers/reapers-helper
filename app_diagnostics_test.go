package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/applog"
	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
)

type nearbyRunner struct{ stubRunner }

func (r nearbyRunner) Run(ctx context.Context, path string, args []string, stdin []byte) ([]byte, []byte, error) {
	var req struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(stdin, &req)
	switch req.Command {
	case "list_nearby":
		return []byte(`{"objects":[{"name":"Asteroid Belt","kind":"belt","distance_m":12000}]}`), nil, nil
	case "list_visible_structures":
		return []byte(`{"structures":[{"name":"Smart Gate","kind":"structure","distance":850}]}`), nil, nil
	}
	return r.stubRunner.Run(ctx, path, args, stdin)
}

func newDiagnosticsApp(t *testing.T, running bool) *App {
	t.Helper()
	store := keychain.NewMemoryStore()
	cfg := config.Config{
		Origin:              "http://127.0.0.1:1",
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: store})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "reapers-helper", "observe", nearbyRunner{})
	return newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(running), nil)
}

func TestAppSitrepSuggestionRequiresPairedClientThenPrefills(t *testing.T) {
	app := newDiagnosticsApp(t, false)
	if s := app.GetSitrepSuggestion(); s.Available || s.Reason == "" || s.ObservedAtISO == "" {
		t.Fatalf("idle client must explain why there is no suggestion: %+v", s)
	}

	app = newDiagnosticsApp(t, true)
	app.sync.SyncOnce(context.Background())
	s := app.GetSitrepSuggestion()
	if !s.Available || len(s.Sightings) != 2 || !strings.Contains(s.Fact, "Smart Gate (structure, 850 m)") {
		t.Fatalf("expected prefill from nearby objects: %+v", s)
	}
}

func TestAppLogsCaptureClientErrorsAndAreReadable(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "reapers-helper.log")
	t.Setenv(applog.EnvLogFile, logPath)
	cleanup, err := applog.Setup(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	app := newDiagnosticsApp(t, false)
	if err := app.LogClientError("  "); err == nil {
		t.Fatalf("empty client error should be rejected")
	}
	if err := app.LogClientError("sitrep-feedback: boom\nsecond line"); err != nil {
		t.Fatal(err)
	}
	view, err := app.GetLogs()
	if err != nil || view.Path != logPath || !strings.Contains(view.Text, "ERROR ui: sitrep-feedback: boom | second line") {
		t.Fatalf("GetLogs = %+v, %v", view, err)
	}
}
