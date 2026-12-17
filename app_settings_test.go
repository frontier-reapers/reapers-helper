package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v2/pkg/options"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/fitwatch"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
)

// shipRunner serves a one-section ship whose hull section type is configurable.
type shipRunner struct{ sectionType int }

func (r shipRunner) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
	if len(args) == 1 && args[0] == "list" {
		return []byte(`[{"character_id":"c1","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
	}
	var req struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(stdin, &req)
	switch req.Command {
	case "get_ship_state":
		return []byte(`{"name":"Scout One","type_name":"Reiver"}`), nil, nil
	case "list_sections":
		raw, _ := json.Marshal(map[string]any{"sections": []any{map[string]any{"section_id": 10, "type_id": r.sectionType, "type_name": "Hull Root", "root": true}}})
		return raw, nil, nil
	case "list_modules":
		return []byte(`{"ship_powered":true,"modules":[{"module_id":"m1","type_id":95302,"type_name":"Emergency Printer","online":true,"placement":{"section_id":10,"x":-1,"y":-4,"level":0,"rotation":0,"tip_x":0,"tip_y":0}}]}`), nil, nil
	case "list_module_links":
		return []byte(`{"links":[]}`), nil, nil
	}
	return []byte(`{}`), nil, nil
}

type fitHarness struct {
	app       *App
	prefsPath string
	posted    int
}

func newFitHarness(t *testing.T, sectionType int) *fitHarness {
	t.Helper()
	h := &fitHarness{prefsPath: filepath.Join(t.TempDir(), "preferences.json")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/account/character":
			_ = json.NewEncoder(w).Encode(arsenal.AccountCharacter{CharacterID: "c", Name: "Reaper One", Role: "member", Wallet: "0x1"})
		case r.URL.Path == "/api/fittings" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.URL.Path == "/api/fittings" && r.Method == http.MethodPost:
			h.posted++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(arsenal.SavedFittingSummary{ID: "new", Name: "Scout One", Version: 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	store := keychain.NewMemoryStore()
	sess, _ := json.Marshal(oauth.StoredSession{Origin: srv.URL, ClientID: "cid", AccessToken: "tok", RefreshToken: "ref",
		Scope: "account:read fittings:read fittings:write", ExpiresAt: time.Now().Add(time.Hour)})
	_ = store.Set("oauth-session:"+srv.URL, string(sess))

	cfg := config.Config{Origin: srv.URL, ProgramName: "reapers-helper", GhostScopes: "observe",
		PollInterval: 30 * time.Second, ClientCheckInterval: 10 * time.Second, MinimizeToTray: true}
	mgr := oauth.NewManager(oauth.Options{Origin: srv.URL, Store: store, HTTPClient: srv.Client()})
	api := arsenal.NewClient(srv.URL, mgr, srv.Client())
	gh := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "reapers-helper", "observe", shipRunner{sectionType: sectionType})
	h.app = newAppWithDeps(cfg, mgr, api, gh, stubProc(true), nil)
	h.app.prefsPath = h.prefsPath
	h.app.restoreSession(context.Background())
	h.app.sync.SyncOnce(context.Background())
	return h
}

func TestSettingsPersistValidateAndApply(t *testing.T) {
	h := newFitHarness(t, 98357)
	app := h.app
	view := app.GetSettings()
	if !view.Settings.FitPromptEnabled || view.Settings.FitCheckMinutes != 10 || view.Path != h.prefsPath {
		t.Fatalf("unexpected defaults: %+v", view)
	}

	bad := view.Settings
	bad.FitCheckMinutes = 0
	if _, err := app.SaveSettings(bad); err == nil {
		t.Fatalf("invalid settings must be rejected")
	}

	next := view.Settings
	next.FitCheckMinutes = 30
	next.SyncIntervalSeconds = 120
	next.MinimizeToTray = false
	st, err := app.SaveSettings(next)
	if err != nil || st.Settings.FitCheckMinutes != 30 || st.MinimizeToTray {
		t.Fatalf("SaveSettings = %+v, %v", st, err)
	}
	if got := config.LoadPreferences(h.prefsPath).EffectiveSettings(app.cfg); got != next {
		t.Fatalf("settings not persisted: %+v", got)
	}
	if reset, err := app.ResetSettings(); err != nil || reset.Settings.FitCheckMinutes != 10 {
		t.Fatalf("ResetSettings = %+v, %v", reset, err)
	}
}

func TestFitPromptSubmitDismissAndInterval(t *testing.T) {
	h := newFitHarness(t, 98357)
	app := h.app
	ctx := context.Background()

	app.fitWatchTick(ctx)
	st := app.GetState()
	if st.FitPrompt == nil || st.FitPrompt.Kind != fitwatch.KindSubmit {
		t.Fatalf("expected a submit prompt, got %+v", st.FitPrompt)
	}

	// The configured interval (10 min default) prevents another check right away.
	app.setFitPrompt(nil)
	app.fitWatchTick(ctx)
	if app.GetState().FitPrompt != nil {
		t.Fatalf("a second check inside the interval must not run")
	}

	// Submitting clears the prompt and remembers the fit.
	app.resetFitState()
	app.fitWatchTick(ctx)
	if _, err := app.SubmitPromptedFit(); err != nil || h.posted != 1 {
		t.Fatalf("SubmitPromptedFit err=%v posted=%d", err, h.posted)
	}
	app.resetFitState()
	app.fitWatchTick(ctx)
	if app.GetState().FitPrompt != nil {
		t.Fatalf("a fit just submitted must not prompt again")
	}

	// "Don't ask again" persists across a fresh watcher (restart).
	h2 := newFitHarness(t, 98357)
	h2.app.fitWatchTick(ctx)
	if h2.app.GetState().FitPrompt == nil {
		t.Fatalf("expected prompt")
	}
	h2.app.DismissFitPrompt(true)
	if !config.LoadPreferences(h2.prefsPath).IsFitDismissed(h2.app.prefs.DismissedFits[0]) {
		t.Fatalf("dismissed fit not persisted")
	}
	h2.app.fitwatch = fitwatch.New(h2.app.ghost, h2.app.api)
	h2.app.resetFitState()
	h2.app.fitWatchTick(ctx)
	if h2.app.GetState().FitPrompt != nil {
		t.Fatalf("permanently dismissed fit must not prompt after restart")
	}

	// Disabling the prompt clears it and stops checks.
	h3 := newFitHarness(t, 98357)
	h3.app.fitWatchTick(ctx)
	off := h3.app.settings()
	off.FitPromptEnabled = false
	if _, err := h3.app.SaveSettings(off); err != nil || h3.app.GetState().FitPrompt != nil {
		t.Fatalf("disabling must clear the prompt: %v", err)
	}
}

func TestUnsupportedHullPromptOffersBugReport(t *testing.T) {
	h := newFitHarness(t, 987654321)
	h.app.fitWatchTick(context.Background())
	p := h.app.GetState().FitPrompt
	if p == nil || p.Kind != fitwatch.KindUnsupported || len(p.Unsupported) != 1 {
		t.Fatalf("expected unsupported prompt, got %+v", p)
	}
	var opened string
	h.app.openURLFn = func(u string) error { opened = u; return nil }
	if err := h.app.ReportUnsupportedFit(); err != nil || !strings.Contains(opened, "issues/new") || !strings.Contains(opened, "987654321") {
		t.Fatalf("report url = %q err=%v", opened, err)
	}
	h.app.DismissFitPrompt(false)
	if h.app.GetState().FitPrompt != nil {
		t.Fatalf("dismissed unsupported prompt must hide")
	}
	if err := h.app.ReportUnsupportedFit(); err == nil {
		t.Fatalf("nothing to report after dismissal")
	}
}

func TestWindowStateIsSavedRestoredAndClamped(t *testing.T) {
	h := newFitHarness(t, 98357)
	app := h.app
	reading := windowReading{state: config.WindowState{X: 120, Y: 80, Width: 900, Height: 700}}
	app.readWindowFn = func() (windowReading, bool) { return reading, true }

	app.SaveWindowState()
	if w := config.LoadPreferences(h.prefsPath).Window; w == nil || *w != reading.state {
		t.Fatalf("window not saved: %+v", w)
	}

	// Maximised keeps the previous normal bounds and records the state.
	reading = windowReading{state: config.WindowState{Width: 1920, Height: 1080}, maximised: true}
	app.SaveWindowState()
	if w := config.LoadPreferences(h.prefsPath).Window; w == nil || w.Width != 900 || !w.Maximised {
		t.Fatalf("maximised state wrong: %+v", w)
	}

	// A minimised window (bogus coordinates) is never saved.
	reading = windowReading{state: config.WindowState{X: -32000, Y: -32000, Width: 160, Height: 28}, minimised: true}
	app.SaveWindowState()
	if w := config.LoadPreferences(h.prefsPath).Window; w == nil || w.X != 120 {
		t.Fatalf("minimised window must not overwrite: %+v", w)
	}

	var gotX, gotY int
	app.setPositionFn = func(x, y int) { gotX, gotY = x, y }
	app.screenSizeFn = func() (int, int) { return 1000, 800 }
	app.prefs.Window = &config.WindowState{X: 5000, Y: -40, Width: 900, Height: 700}
	app.restoreWindowPosition()
	if gotX != 900 || gotY != 0 {
		t.Fatalf("off-screen position must be clamped on screen, got %d,%d", gotX, gotY)
	}

	w, hgt, state := initialWindow(&config.WindowState{Width: 1000, Height: 650, Maximised: true})
	if w != 1000 || hgt != 650 || state != options.Maximised {
		t.Fatalf("initialWindow = %d,%d,%v", w, hgt, state)
	}
	if w, hgt, state = initialWindow(nil); w != 760 || hgt != 720 || state != options.Normal {
		t.Fatalf("default window wrong: %d,%d,%v", w, hgt, state)
	}
}
