package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/tray"
	"github.com/frontier-reapers/reapers-helper/internal/updater"
)

type stubProc bool

func (p stubProc) IsClientRunning() bool { return bool(p) }

type stubRunner struct{}

func (stubRunner) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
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
		return []byte(`{"sections":[{"section_id":10,"type_id":98357,"type_name":"Exclave General Root 02","root":true}]}`), nil, nil
	case "list_modules":
		return []byte(`{"ship_powered":true,"modules":[{"module_id":"m1","type_id":95302,"type_name":"Emergency Printer","online":true,"placement":{"section_id":10,"x":-1,"y":-4,"level":0,"rotation":0,"tip_x":0,"tip_y":0}}]}`), nil, nil
	case "list_module_links":
		return []byte(`{"links":[]}`), nil, nil
	default:
		return []byte(`{}`), nil, nil
	}
}

func TestAppSubmitSitrepAndCurrentFit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/account/character":
			_ = json.NewEncoder(w).Encode(arsenal.AccountCharacter{
				CharacterID: "char-1", Name: "Reaper One", Role: "member", Wallet: "0x11112222",
			})
		case "/api/worlds":
			_ = json.NewEncoder(w).Encode(arsenal.WorldCatalog{ActiveWorldID: "stillness:c8", Version: 2})
		case "/api/fittings":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(arsenal.SavedFittingSummary{ID: "fit-uuid", Name: "Scout One", Version: 1})
		case "/api/intel/sitreps":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(arsenal.SitrepReceipt{ID: "rep-uuid", ReportSeq: 1, WorldID: "stillness:c8", Status: "pending"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := keychain.NewMemoryStore()
	sessRaw, _ := json.Marshal(oauth.StoredSession{
		Origin:       srv.URL,
		ClientID:     "cid",
		AccessToken:  "tok",
		RefreshToken: "ref",
		Scope:        "account:read map:read fittings:write intel:write",
		ExpiresAt:    time.Now().Add(10 * time.Minute),
	})
	_ = store.Set("oauth-session:"+srv.URL, string(sessRaw))

	cfg := config.Config{
		Origin:              srv.URL,
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: srv.URL, Store: store, HTTPClient: srv.Client()})
	apiClient := arsenal.NewClient(srv.URL, oauthMgr, srv.Client())
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "reapers-helper", "observe", stubRunner{})

	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(true), nil)
	app.restoreSession(context.Background())
	app.sync.SyncOnce(context.Background())

	st := app.GetState()
	if !st.Connected || st.Account == nil || st.Account.Wallet != "0x11112222" {
		t.Fatalf("unexpected connected state: %+v", st)
	}
	if st.Version == "" || st.Update.State != "disabled" {
		t.Fatalf("unexpected version/update state: version=%q update=%+v", st.Version, st.Update)
	}
	if st.CharacterMismatch {
		t.Fatalf("expected matching characters, got mismatch")
	}

	fit, err := app.SubmitCurrentFit(FitSubmitInput{Name: "Scout One", Notes: "Test"})
	if err != nil || fit.ID != "fit-uuid" {
		t.Fatalf("SubmitCurrentFit = (%+v, %v)", fit, err)
	}
	if catJSON := app.GetFittingCatalog(); len(catJSON) < 1000 {
		t.Fatalf("GetFittingCatalog returned unexpectedly small JSON (%d bytes)", len(catJSON))
	}

	rep, err := app.SubmitSitrep(SitrepFormInput{ObservedFact: "Saw hostile scout at gate"})
	if err != nil || rep.ID != "rep-uuid" {
		t.Fatalf("SubmitSitrep = (%+v, %v)", rep, err)
	}
}

func TestAppMinimizeToTrayAndQuit(t *testing.T) {
	newTestApp := func(minimizeToTray bool, startTray func(tray.Options) (*tray.Handle, error)) (*App, *int, *int, *int) {
		hideCalls := 0
		showCalls := 0
		quitCalls := 0

		store := keychain.NewMemoryStore()
		cfg := config.Config{
			Origin:              "https://arsenal.reapers.win",
			ProgramName:         "reapers-helper",
			GhostScopes:         "observe",
			PollInterval:        30 * time.Second,
			ClientCheckInterval: 10 * time.Second,
			MinimizeToTray:      minimizeToTray,
		}
		oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: store})
		apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
		ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: false}, "reapers-helper", "observe", stubRunner{})

		app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(false), nil)
		app.emitFn = func(string, any) {}
		app.startTrayFn = startTray
		app.hideWindowFn = func() { hideCalls++ }
		app.showWindowFn = func() { showCalls++ }
		app.quitFn = func() { quitCalls++ }
		return app, &hideCalls, &showCalls, &quitCalls
	}

	// 1. MinimizeToTray=true + active tray hides on close, shows on ShowWindow, exits on Quit, and stops tray on shutdown.
	trayStopped := false
	app, hideCalls, showCalls, quitCalls := newTestApp(true, func(tray.Options) (*tray.Handle, error) {
		return tray.NewHandle(func() { trayStopped = true }), nil
	})
	app.startup(context.Background())

	if !app.GetState().MinimizeToTray {
		t.Fatalf("expected GetState().MinimizeToTray == true")
	}
	if !app.beforeClose(context.Background()) {
		t.Fatalf("expected beforeClose to intercept close and return true")
	}
	if *hideCalls != 1 {
		t.Fatalf("hideCalls = %d, want 1", *hideCalls)
	}

	app.ShowWindow()
	if *showCalls != 1 {
		t.Fatalf("showCalls = %d, want 1", *showCalls)
	}

	app.Quit()
	if *quitCalls != 1 {
		t.Fatalf("quitCalls = %d, want 1", *quitCalls)
	}
	if app.beforeClose(context.Background()) {
		t.Fatalf("expected beforeClose to allow close (return false) after Quit")
	}
	if *hideCalls != 1 {
		t.Fatalf("hideCalls = %d after Quit, want 1", *hideCalls)
	}

	app.shutdown(context.Background())
	if !trayStopped {
		t.Fatalf("expected tray handle Stop() to be called on shutdown")
	}

	// 2. MinimizeToTray=false allows close even when tray is active.
	appNoMin, hideCalls2, _, _ := newTestApp(false, func(tray.Options) (*tray.Handle, error) {
		return tray.NewHandle(func() {}), nil
	})
	appNoMin.startup(context.Background())
	if appNoMin.GetState().MinimizeToTray {
		t.Fatalf("expected GetState().MinimizeToTray == false")
	}
	if appNoMin.beforeClose(context.Background()) {
		t.Fatalf("expected beforeClose == false when MinimizeToTray is false")
	}
	if *hideCalls2 != 0 {
		t.Fatalf("hideCalls = %d, want 0", *hideCalls2)
	}
	appNoMin.shutdown(context.Background())

	// 3. MinimizeToTray=true + tray unavailable allows close so app doesn't become headless/unclosable.
	appNoTray, hideCalls3, _, _ := newTestApp(true, func(tray.Options) (*tray.Handle, error) {
		return nil, tray.ErrUnavailable
	})
	appNoTray.startup(context.Background())
	if appNoTray.GetState().MinimizeToTray {
		t.Fatalf("expected GetState().MinimizeToTray == false when tray is unavailable")
	}
	if appNoTray.beforeClose(context.Background()) {
		t.Fatalf("expected beforeClose == false when tray is unavailable")
	}
	if *hideCalls3 != 0 {
		t.Fatalf("hideCalls = %d, want 0", *hideCalls3)
	}
	appNoTray.shutdown(context.Background())
}

func TestAppSignalTriggersQuitInsteadOfMinimizeToTray(t *testing.T) {
	store := keychain.NewMemoryStore()
	cfg := config.Config{
		Origin:              "https://arsenal.reapers.win",
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
		MinimizeToTray:      true,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: store})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: false}, "reapers-helper", "observe", stubRunner{})

	quitCh := make(chan struct{}, 1)
	hideCalls := 0
	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(false), nil)
	app.emitFn = func(string, any) {}
	app.startTrayFn = func(tray.Options) (*tray.Handle, error) {
		return tray.NewHandle(func() {}), nil
	}
	app.hideWindowFn = func() { hideCalls++ }
	app.quitFn = func() {
		select {
		case quitCh <- struct{}{}:
		default:
		}
	}
	app.exitFn = func(int) {}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.startup(ctx)
	defer app.shutdown(context.Background())

	sigCh := make(chan os.Signal, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.watchSignals(ctx, sigCh)
	}()

	sigCh <- os.Interrupt
	select {
	case <-quitCh:
	case <-time.After(time.Second):
		t.Fatal("expected SIGINT to trigger app.Quit()")
	}

	if app.beforeClose(context.Background()) {
		t.Fatal("expected beforeClose to allow shutdown (return false) after SIGINT")
	}
	if hideCalls != 0 {
		t.Fatalf("hideCalls = %d, want 0", hideCalls)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchSignals did not exit on context cancel")
	}
}

func TestAppChooseAndResetGhostCLI(t *testing.T) {
	tmp := t.TempDir()
	fakeCLI := filepath.Join(tmp, "liminality", "bin64", "ghostprotocol.exe")
	if err := os.MkdirAll(filepath.Dir(fakeCLI), 0o755); err != nil {
		t.Fatalf("mkdir fake cli dir: %v", err)
	}
	if err := os.WriteFile(fakeCLI, []byte("stub"), 0o600); err != nil {
		t.Fatalf("write fake cli: %v", err)
	}
	prefsPath := filepath.Join(tmp, "preferences.json")

	store := keychain.NewMemoryStore()
	cfg := config.Config{
		Origin:              "https://arsenal.reapers.win",
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		Server:              "stillness",
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: store})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/missing/ghostprotocol", Exists: false, Server: "stillness"}, "reapers-helper", "observe", stubRunner{})

	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(false), nil)
	app.prefsPath = prefsPath
	app.emitFn = func(string, any) {}

	// 1. Cancel dialog keeps state unchanged.
	app.openFileDialogFn = func(runtime.OpenDialogOptions) (string, error) {
		return "", nil
	}
	st, err := app.ChooseGhostCLI()
	if err != nil {
		t.Fatalf("ChooseGhostCLI cancel error: %v", err)
	}
	if st.Sync.CLIExists || st.Sync.CLIExplicit {
		t.Fatalf("expected unchanged CLI after cancel, got %+v", st.Sync)
	}

	// 2. Selecting a valid file persists preference and updates state.
	var seenOpts runtime.OpenDialogOptions
	app.openFileDialogFn = func(opts runtime.OpenDialogOptions) (string, error) {
		seenOpts = opts
		return fakeCLI, nil
	}
	st, err = app.ChooseGhostCLI()
	if err != nil {
		t.Fatalf("ChooseGhostCLI select error: %v", err)
	}
	if seenOpts.Title == "" || !seenOpts.TreatPackagesAsDirectories {
		t.Fatalf("unexpected dialog options: %+v", seenOpts)
	}
	if !st.Sync.CLIExists || !st.Sync.CLIExplicit || st.Sync.CLIPath != fakeCLI || st.Sync.Server != "liminality" {
		t.Fatalf("unexpected state after ChooseGhostCLI: %+v", st.Sync)
	}
	saved := config.LoadPreferences(prefsPath)
	if saved.GhostCLI != fakeCLI {
		t.Fatalf("saved preferences GhostCLI = %q, want %q", saved.GhostCLI, fakeCLI)
	}

	// 3. Reject directory or missing path.
	if _, err := app.SetGhostCLI(filepath.Dir(fakeCLI)); err == nil {
		t.Fatalf("expected error when selecting a directory")
	}
	if _, err := app.SetGhostCLI(filepath.Join(tmp, "does-not-exist.exe")); err == nil {
		t.Fatalf("expected error when selecting a missing file")
	}

	// 3b. Reject arbitrary executables: the helper runs this path.
	other := filepath.Join(tmp, "not-ghost.sh")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetGhostCLI(other); err == nil {
		t.Fatalf("expected error for a non-GhostProtocol executable name")
	}

	// 4. Reset clears explicit preference and updates state.
	st, err = app.ResetGhostCLI()
	if err != nil {
		t.Fatalf("ResetGhostCLI error: %v", err)
	}
	if st.Sync.CLIExplicit {
		t.Fatalf("expected CLIExplicit == false after reset, got %+v", st.Sync)
	}
	afterReset := config.LoadPreferences(prefsPath)
	if afterReset.GhostCLI != "" || afterReset.DetectedGhostCLI != "" {
		t.Fatalf("expected preferences cleared on reset, got %+v", afterReset)
	}
}

type failingListRunner struct {
	fail      bool
	listCalls int
	otherCall int
}

func (r *failingListRunner) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
	if len(args) == 1 && args[0] == "list" {
		r.listCalls++
		if r.fail {
			return nil, []byte("fatal startup crash"), errors.New("exit status 1")
		}
		return []byte(`[{"character_id":"c1","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
	}
	r.otherCall++
	return (stubRunner{}).Run(context.Background(), "", args, stdin)
}

func TestAppCircuitBreakerBlocksGhostCallsAndRearmRecovers(t *testing.T) {
	store := keychain.NewMemoryStore()
	cfg := config.Config{
		Origin:              "https://arsenal.reapers.win",
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		Server:              "stillness",
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: store})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	runner := &failingListRunner{fail: true}
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true, Server: "stillness"}, "reapers-helper", "observe", runner)

	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(true), nil)
	app.emitFn = func(string, any) {}

	for i := 0; i < 5; i++ {
		app.SyncNow()
	}
	st := app.GetState()
	if !st.Sync.CircuitOpen || st.Sync.ConsecutiveFailures != 5 {
		t.Fatalf("expected circuit open after 5 failures, got %+v", st.Sync)
	}

	callsAtTrip := runner.listCalls
	// SyncNow, PairGhostProtocol, and InspectCurrentFit must be blocked without invoking GhostProtocol.
	stAfterSync := app.SyncNow()
	if !stAfterSync.Sync.CircuitOpen || runner.listCalls != callsAtTrip {
		t.Fatalf("expected SyncNow blocked while circuit open, listCalls %d -> %d", callsAtTrip, runner.listCalls)
	}
	if _, err := app.PairGhostProtocol("Reaper One"); err == nil || !strings.Contains(err.Error(), "Re-arm") {
		t.Fatalf("expected circuit open error from PairGhostProtocol, got %v", err)
	}
	if _, err := app.InspectCurrentFit(FitSubmitInput{}); err == nil || !strings.Contains(err.Error(), "Re-arm") {
		t.Fatalf("expected circuit open error from InspectCurrentFit, got %v", err)
	}
	if runner.otherCall != 0 {
		t.Fatalf("expected 0 GhostProtocol pair/inspect calls while circuit open, got %d", runner.otherCall)
	}

	// Fix runner and re-arm.
	runner.fail = false
	rearmed := app.RearmSync()
	if rearmed.Sync.CircuitOpen || rearmed.Sync.ConsecutiveFailures != 0 {
		t.Fatalf("expected RearmSync to clear circuit state, got %+v", rearmed.Sync)
	}
	afterRecover := app.SyncNow()
	if afterRecover.Sync.CircuitOpen || !afterRecover.Sync.SelectedPaired || afterRecover.Sync.LastError != "" {
		t.Fatalf("expected healthy sync after RearmSync, got %+v", afterRecover.Sync)
	}
	if _, err := app.InspectCurrentFit(FitSubmitInput{Name: "Scout One"}); err != nil {
		t.Fatalf("expected InspectCurrentFit to succeed after RearmSync, got %v", err)
	}
}

func TestTelemetryConsentRequiresMatchingConsentVersion(t *testing.T) {
	ts := int64(1700000000000)
	if hasCurrentTelemetryConsent(nil) {
		t.Fatal("nil account should not have consent")
	}
	if hasCurrentTelemetryConsent(&arsenal.AccountCharacter{TelemetryConsentVersion: "telemetry-v1"}) {
		t.Fatal("nil timestamp should not have consent")
	}
	if hasCurrentTelemetryConsent(&arsenal.AccountCharacter{TelemetryConsentAt: &ts, TelemetryConsentVersion: "telemetry-v0"}) {
		t.Fatal("outdated consent version should not satisfy current consent")
	}
	if hasCurrentTelemetryConsent(&arsenal.AccountCharacter{TelemetryConsentAt: &ts, TelemetryConsentVersion: ""}) {
		t.Fatal("empty consent version should not satisfy current consent")
	}
	if !hasCurrentTelemetryConsent(&arsenal.AccountCharacter{TelemetryConsentAt: &ts, TelemetryConsentVersion: "telemetry-v1"}) {
		t.Fatal("matching telemetry-v1 consent version with timestamp should satisfy consent")
	}
}

func TestAppApplyUpdateAndOpenRelease(t *testing.T) {
	upd := updater.New(updater.Options{
		Enabled:        true,
		Repo:           "frontier-reapers/reapers-helper",
		CurrentVersion: "v0.1.0",
		StartupDelay:   -1,
		RestartDelay:   -1,
		StatePath:      filepath.Join(t.TempDir(), "updater-state.json"),
	})
	cfg := config.Config{Origin: "https://arsenal.reapers.win"}
	oauthMgr := oauth.NewManager(oauth.Options{
		Origin: cfg.Origin,
		Store:  keychain.NewMemoryStore(),
	})
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{}, "reapers-helper", "observe", stubRunner{})
	app := newAppWithDeps(cfg, oauthMgr, arsenal.NewClient(cfg.Origin, oauthMgr, nil), ghostClient, stubProc(false), upd)

	// Without a discovered update, both ApplyUpdate and OpenUpdateRelease must return clean errors.
	if _, err := app.ApplyUpdate(); err == nil || !strings.Contains(err.Error(), "no update available") {
		t.Fatalf("expected no update available error, got %v", err)
	}
	if err := app.OpenUpdateRelease(); err == nil || !strings.Contains(err.Error(), "no release URL") {
		t.Fatalf("expected no release URL error, got %v", err)
	}
	if err := app.OpenUpdateStore(); err == nil || !strings.Contains(err.Error(), "no Microsoft Store URL") {
		t.Fatalf("expected no Microsoft Store URL error, got %v", err)
	}
}

func TestAppCheckForUpdateTriggersImmediateCheck(t *testing.T) {
	assetName := updater.AssetName(goruntime.GOOS, goruntime.GOARCH)
	hits := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v0.2.0",
			"html_url": "https://github.com/frontier-reapers/reapers-helper/releases/tag/v0.2.0",
			"assets": []map[string]any{
				{"name": assetName, "browser_download_url": srv.URL + "/" + assetName},
				{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/sums"},
				{"name": "SHA256SUMS.txt.sig", "browser_download_url": srv.URL + "/sums.sig"},
			},
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	upd := updater.New(updater.Options{
		Enabled:           true,
		Repo:              "frontier-reapers/reapers-helper",
		CurrentVersion:    "v0.1.0",
		CheckInterval:     4 * time.Hour,
		StartupDelay:      -1,
		RestartDelay:      -1,
		StatePath:         filepath.Join(t.TempDir(), "updater-state.json"),
		APIBaseURL:        srv.URL,
		AllowLoopbackHTTP: true,
		HTTPClient:        srv.Client(),
		Now:               func() time.Time { return now },
	})
	cfg := config.Config{Origin: "https://arsenal.reapers.win"}
	oauthMgr := oauth.NewManager(oauth.Options{
		Origin: cfg.Origin,
		Store:  keychain.NewMemoryStore(),
	})
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{}, "reapers-helper", "observe", stubRunner{})
	app := newAppWithDeps(cfg, oauthMgr, arsenal.NewClient(cfg.Origin, oauthMgr, nil), ghostClient, stubProc(false), upd)

	st := app.CheckForUpdate()
	if hits != 1 || st.Update.State != "available" || st.Update.LatestVersion != "v0.2.0" {
		t.Fatalf("CheckForUpdate: hits=%d update=%+v", hits, st.Update)
	}

	// Second immediate click within 5s must be debounced.
	st2 := app.CheckForUpdate()
	if hits != 1 || st2.Update.State != "available" {
		t.Fatalf("debounced CheckForUpdate: hits=%d update=%+v", hits, st2.Update)
	}
}

type showInfoStubRunner struct {
	showInfoErr  bool
	sawTypeIDArg bool
	sawShowInfo  bool
}

func (s *showInfoStubRunner) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
	if len(args) == 1 && args[0] == "list" {
		return []byte(`[{"character_id":"c1","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
	}
	var req struct {
		Command   string         `json:"command"`
		Arguments map[string]any `json:"arguments"`
	}
	_ = json.Unmarshal(stdin, &req)
	switch req.Command {
	case "get_ship_state":
		return []byte(`{"name":"Scout One","type_name":"Assembly","type_id":95968,"ship_item_id":1000002216224}`), nil, nil
	case "list_sections":
		return []byte(`{"sections":[{"section_id":10,"type_id":98357,"type_name":"Exclave General Root 02","root":true}]}`), nil, nil
	case "list_modules":
		return []byte(`{"ship_powered":true,"modules":[{"module_id":"m1","type_id":95302,"type_name":"Emergency Printer","online":true,"placement":{"section_id":10,"x":-1,"y":-4,"level":0,"rotation":0,"tip_x":0,"tip_y":0}}]}`), nil, nil
	case "list_module_links":
		return []byte(`{"links":[]}`), nil, nil
	case "show_info":
		s.sawShowInfo = true
		if _, has := req.Arguments["type_id"]; has {
			s.sawTypeIDArg = true
		}
		if s.showInfoErr {
			return nil, []byte(`{"ok":false,"error":"game_error","reason":"unknown_object"}`), errors.New("exit status 1")
		}
		return []byte(`{"title":"Assembly","type_id":95968,"item_id":1000002216224,"description":"","attributes":[{"attribute_id":5633,"name":"Fuel Capacity","value":"1,997.8 units"},{"attribute_id":11,"name":"Power Grid","value":"0.0 / 3.8 MW"},{"attribute_id":null,"name":"Hull Class","value":"Modular Assembly"}]}`), nil, nil
	default:
		return []byte(`{}`), nil, nil
	}
}

func TestAppSubmitCurrentFitShowInfoAndGracefulDegradation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		showInfoErr bool
		wantPresent bool
	}{
		{name: "includes shipShowInfo", showInfoErr: false, wantPresent: true},
		{name: "degrades gracefully on show_info error", showInfoErr: true, wantPresent: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/account/character":
					_ = json.NewEncoder(w).Encode(arsenal.AccountCharacter{CharacterID: "char-1", Name: "Reaper One", Role: "member", Wallet: "0x1"})
				case "/api/fittings":
					_ = json.NewDecoder(r.Body).Decode(&posted)
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(arsenal.SavedFittingSummary{ID: "fit-1", Name: "Scout One", Version: 1})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			store := keychain.NewMemoryStore()
			sessRaw, _ := json.Marshal(oauth.StoredSession{
				Origin: srv.URL, ClientID: "cid", AccessToken: "tok", RefreshToken: "ref",
				Scope: "account:read map:read fittings:write", ExpiresAt: time.Now().Add(10 * time.Minute),
			})
			_ = store.Set("oauth-session:"+srv.URL, string(sessRaw))
			runner := &showInfoStubRunner{showInfoErr: tc.showInfoErr}
			cfg := config.Config{Origin: srv.URL, ProgramName: "reapers-helper", GhostScopes: "observe", PollInterval: 30 * time.Second, ClientCheckInterval: 10 * time.Second}
			oauthMgr := oauth.NewManager(oauth.Options{Origin: srv.URL, Store: store, HTTPClient: srv.Client()})
			apiClient := arsenal.NewClient(srv.URL, oauthMgr, srv.Client())
			ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "reapers-helper", "observe", runner)
			app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(true), nil)
			app.restoreSession(context.Background())
			app.sync.SyncOnce(context.Background())

			if _, err := app.SubmitCurrentFit(FitSubmitInput{Name: "Scout One"}); err != nil {
				t.Fatalf("SubmitCurrentFit failed: %v", err)
			}
			if !runner.sawShowInfo || runner.sawTypeIDArg {
				t.Fatalf("show_info call flags: sawShowInfo=%v sawTypeIDArg=%v", runner.sawShowInfo, runner.sawTypeIDArg)
			}
			_, has := posted["shipShowInfo"]
			if has != tc.wantPresent {
				t.Fatalf("posted shipShowInfo present=%v, want=%v (body=%+v)", has, tc.wantPresent, posted)
			}
		})
	}
}

func TestOpenArsenalUsesConfiguredOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin string
		want   string
	}{
		{origin: config.DefaultOrigin, want: config.DefaultOrigin},
		{origin: "https://staging.example.test/", want: "https://staging.example.test"},
		{origin: "http://localhost:3000", want: "http://localhost:3000"},
		{origin: "file:///tmp/example"},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			var opened string
			app := &App{cfg: config.Config{Origin: tc.origin}, openURLFn: func(url string) error {
				opened = url
				return nil
			}}
			if err := app.OpenArsenal(); (err != nil) != (tc.want == "") || opened != tc.want {
				t.Fatalf("OpenArsenal() opened %q, want %q; err = %v", opened, tc.want, err)
			}
			opened = ""
			wantPrivacy := ""
			if tc.want != "" {
				wantPrivacy = tc.want + "/privacy"
			}
			if err := app.OpenPrivacyNotice(); (err != nil) != (wantPrivacy == "") || opened != wantPrivacy {
				t.Fatalf("OpenPrivacyNotice() opened %q, want %q; err = %v", opened, wantPrivacy, err)
			}
			opened = ""
			wantConns := ""
			if tc.want != "" {
				wantConns = tc.want + "/account/connections"
			}
			if err := app.OpenAccountConnections(); (err != nil) != (wantConns == "") || opened != wantConns {
				t.Fatalf("OpenAccountConnections() opened %q, want %q; err = %v", opened, wantConns, err)
			}
		})
	}
}

type logoutFailDeleteStore struct {
	keychain.Store
	delErr error
}

func (s logoutFailDeleteStore) Delete(key string) error {
	if s.delErr != nil {
		return s.delErr
	}
	return s.Store.Delete(key)
}

func TestAppLogoutExposesDistinctOutcomeWithoutMislabeledAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/revoke" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mem := keychain.NewMemoryStore()
	sessRaw, _ := json.Marshal(oauth.StoredSession{
		Origin: srv.URL, ClientID: "cid", AccessToken: "tok", RefreshToken: "ref",
		Scope: oauth.DefaultScopes, ExpiresAt: time.Now().Add(time.Hour),
	})
	_ = mem.Set("oauth-session:"+srv.URL, string(sessRaw))
	cfg := config.Config{Origin: srv.URL, ProgramName: "reapers-helper", GhostScopes: "observe", PollInterval: 30 * time.Second, ClientCheckInterval: 10 * time.Second}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: srv.URL, Store: logoutFailDeleteStore{Store: mem, delErr: errors.New("keychain unavailable")}, HTTPClient: srv.Client()})
	apiClient := arsenal.NewClient(srv.URL, oauthMgr, srv.Client())
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: false}, "reapers-helper", "observe", stubRunner{})
	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(false), nil)
	app.emitFn = func(string, any) {}

	st, err := app.Logout()
	if err == nil {
		t.Fatal("expected error when keychain deletion fails")
	}
	if st.AuthError != "" {
		t.Fatalf("AuthError must remain empty so keychain error is not mislabeled as server revoke warning, got %q", st.AuthError)
	}
	if st.LastLogout == nil || !st.LastLogout.LocalSignedOut || st.LastLogout.KeychainCleared || !st.LastLogout.RemoteRevoked || st.LastLogout.KeychainError == "" {
		t.Fatalf("unexpected LastLogout outcome: %+v", st.LastLogout)
	}
}

func TestAppCancelLoginAbortsInFlightSignIn(t *testing.T) {
	cfg := config.Config{Origin: "https://arsenal.reapers.win", ProgramName: "reapers-helper", GhostScopes: "observe", PollInterval: 30 * time.Second, ClientCheckInterval: 10 * time.Second}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: cfg.Origin, Store: keychain.NewMemoryStore()})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: false}, "reapers-helper", "observe", stubRunner{})
	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, stubProc(false), nil)
	app.emitFn = func(string, any) {}

	app.CancelLogin() // no login in flight: must be a no-op

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.mu.Lock()
	app.authBusy = true
	app.loginCancel = cancel
	app.mu.Unlock()

	app.CancelLogin()
	if ctx.Err() == nil {
		t.Fatalf("expected CancelLogin to cancel the in-flight login context")
	}
}
