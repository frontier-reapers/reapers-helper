package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

type recordedRequest struct {
	Method string
	Path   string
	Body   map[string]any
}

type matrixArsenal struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []recordedRequest
	eligible bool
	consent  bool
}

func newMatrixArsenal(t *testing.T, eligible, consent bool) *matrixArsenal {
	t.Helper()
	m := &matrixArsenal{eligible: eligible, consent: consent}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &decoded)
		}
		m.mu.Lock()
		m.requests = append(m.requests, recordedRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Body:   decoded,
		})
		elig := m.eligible
		cons := m.consent
		m.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/account/character":
			var consentAt *int64
			consentVer := ""
			if cons {
				ts := int64(1781000000000)
				consentAt = &ts
				consentVer = telemetry.ConsentVersion
			}
			_ = json.NewEncoder(w).Encode(arsenal.AccountCharacter{
				CharacterID:             "char-1",
				Name:                    "Pilot Alpha",
				Role:                    "member",
				Wallet:                  "0x1111111111111111111111111111111111111111",
				TelemetryEligible:       elig,
				TelemetryConsentAt:      consentAt,
				TelemetryConsentVersion: consentVer,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/worlds":
			_ = json.NewEncoder(w).Encode(arsenal.WorldCatalog{
				ActiveWorldID: "world-1",
				Version:       1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/graph":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "nextCursor": nil})
		case r.Method == http.MethodPost && r.URL.Path == "/api/systems":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/connections":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/killboard/v4/submissions":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(arsenal.KillmailSubmissionResponse{ID: "km-1", Verification: "verified"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/industry/yields":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(arsenal.MiningLogReceipt{Inserted: 1})
		case r.Method == http.MethodPut && r.URL.Path == "/api/telemetry/presence":
			_ = json.NewEncoder(w).Encode(arsenal.PresenceReportResponse{
				OK:         true,
				Status:     "ok",
				ServerTime: time.Now().UnixMilli(),
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/telemetry/errors":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": 0})
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *matrixArsenal) resetRequests() {
	m.mu.Lock()
	m.requests = nil
	m.mu.Unlock()
}

func (m *matrixArsenal) find(method, path string) []recordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []recordedRequest
	for _, req := range m.requests {
		if req.Method == method && req.Path == path {
			out = append(out, req)
		}
	}
	return out
}

func (m *matrixArsenal) syncWriteRequests() []recordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []recordedRequest
	for _, req := range m.requests {
		if req.Method == http.MethodPost && (req.Path == "/api/systems" ||
			req.Path == "/api/connections" ||
			req.Path == "/api/killboard/v4/submissions" ||
			strings.HasPrefix(req.Path, "/api/industry/")) {
			out = append(out, req)
		}
	}
	return out
}

type matrixProc struct {
	exePath string
}

func (p matrixProc) IsClientRunning() bool      { return true }
func (p matrixProc) DetectClient() (bool, string) { return true, p.exePath }

type matrixGhostRunner struct {
	mu      sync.Mutex
	killErr error
}

func (r *matrixGhostRunner) Run(_ context.Context, _ string, args []string, stdin []byte) ([]byte, []byte, error) {
	if len(args) == 1 && args[0] == "list" {
		return []byte(`[{"character_id":"char-1","character_name":"Pilot Alpha","paired_programs":["reapers-helper"]}]`), nil, nil
	}
	var req struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(stdin, &req)
	r.mu.Lock()
	kErr := r.killErr
	r.mu.Unlock()

	switch req.Command {
	case "list_known_systems":
		return []byte(`{"here":{"id":"3001","name":"SYS-ALPHA"},"systems":[{"id":"3002","name":"SYS-BETA"}]}`), nil, nil
	case "list_kill_reports":
		if kErr != nil {
			return nil, nil, kErr
		}
		return []byte(`{"reports":[{"kill_id":"km-1","raw_text":"2026.06.03 14:27:45\nVictim: Alpha\nDestroyed: Reiver\nSystem: SYS-ALPHA\nDamage Taken: 100\nInvolved parties:\nName: Bravo (laid the final blow)\nDamage Done: 100\nDestroyed items:\n(none)\nDropped items:\n(none)"}]}`), nil, nil
	case "list_game_messages":
		return []byte(`{"messages":[{"time":1781000000,"kind":"info","text":"You mined 24 units of Inkstone"}]}`), nil, nil
	case "list_industry":
		return []byte(`{"modules":[]}`), nil, nil
	case "list_ships":
		return []byte(`{"ships":[]}`), nil, nil
	default:
		return []byte(`{}`), nil, nil
	}
}

func setupMatrixApp(
	t *testing.T,
	m *matrixArsenal,
	store keychain.Store,
	prefsPath string,
	scopes string,
	runner *matrixGhostRunner,
	nowFn func() time.Time,
) *App {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "bin64")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(binDir, "exefile.exe")
	cliPath := filepath.Join(binDir, "ghostprotocol.exe")
	if err := os.WriteFile(exePath, []byte("exe"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliPath, []byte("cli"), 0o700); err != nil {
		t.Fatal(err)
	}

	if scopes != "" {
		sessRaw, _ := json.Marshal(oauth.StoredSession{
			Origin:       m.srv.URL,
			ClientID:     "cid",
			AccessToken:  "tok",
			RefreshToken: "ref",
			Scope:        scopes,
			ExpiresAt:    time.Now().Add(time.Hour),
		})
		_ = store.Set("oauth-session:"+m.srv.URL, string(sessRaw))
	}

	cfg := config.Config{
		Origin:              m.srv.URL,
		ProgramName:         "reapers-helper",
		GhostScopes:         "observe",
		Server:              "stillness",
		PollInterval:        15 * time.Second,
		ClientCheckInterval: 5 * time.Second,
	}
	oauthMgr := oauth.NewManager(oauth.Options{Origin: m.srv.URL, Store: store, HTTPClient: m.srv.Client()})
	apiClient := arsenal.NewClient(m.srv.URL, oauthMgr, m.srv.Client())
	ghostClient := ghost.NewClient(ghost.ResolvedCLI{Path: cliPath, Exists: true, Server: "stillness"}, "reapers-helper", "observe", runner)
	app := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, matrixProc{exePath: exePath}, nil)
	app.emitFn = func(string, any) {}

	prefs := config.LoadPreferences(prefsPath)
	app.applyPreferences(prefsPath, prefs)
	if nowFn != nil {
		app.telemetry = telemetry.NewPresenceReporter(telemetry.PresenceOptions{
			Target:             apiClient,
			Scopes:             oauthMgr,
			Ships:              ghostShipsAdapter{client: ghostClient},
			Errors:             app.errorReporter,
			Snapshot:           app.telemetrySnapshot,
			HelperVersion:      "0.4.3",
			Paused:             prefs.TelemetryPaused,
			PausedUntil:        prefs.TelemetryPausedUntil,
			WarningDismissedAt: prefs.TelemetryWarningDismissedAt,
			UpgradeDismissed:   prefs.TelemetryUpgradeDismissed,
			Now:                nowFn,
		})
	}
	app.restoreSession(context.Background())
	return app
}

func TestPrivacyMatrixOutboundFieldsAndPersistence(t *testing.T) {
	allScopes := oauth.UpgradedScopes()
	ctx := context.Background()

	t.Run("PauseStatusOnlyStopsPresenceButSyncAndMiningSystemStillUpload", func(t *testing.T) {
		m := newMatrixArsenal(t, true, true)
		prefsPath := filepath.Join(t.TempDir(), "preferences.json")
		app := setupMatrixApp(t, m, keychain.NewMemoryStore(), prefsPath, allScopes, &matrixGhostRunner{}, nil)

		if _, err := app.PauseTelemetryStatus("1h"); err != nil {
			t.Fatal(err)
		}
		pres := m.find(http.MethodPut, "/api/telemetry/presence")
		if len(pres) != 1 {
			t.Fatalf("expected 1 paused presence request, got %d", len(pres))
		}
		if pres[0].Body["status"] != "paused" {
			t.Fatalf("expected status=paused, got %+v", pres[0].Body)
		}
		if _, has := pres[0].Body["solarSystemId"]; has {
			t.Fatalf("paused presence must omit solarSystemId: %+v", pres[0].Body)
		}
		if _, has := pres[0].Body["solarSystemName"]; has {
			t.Fatalf("paused presence must omit solarSystemName: %+v", pres[0].Body)
		}

		m.resetRequests()
		app.SyncNow()
		app.telemetry.Step(ctx)

		if len(m.find(http.MethodPut, "/api/telemetry/presence")) != 0 {
			t.Fatalf("paused status must not send online heartbeats: %+v", m.find(http.MethodPut, "/api/telemetry/presence"))
		}
		if len(m.find(http.MethodPost, "/api/systems")) != 1 {
			t.Fatalf("expected background map system upload while only Pause Status is active")
		}
		if len(m.find(http.MethodPost, "/api/killboard/v4/submissions")) != 1 {
			t.Fatalf("expected background killmail upload while only Pause Status is active")
		}
		yields := m.find(http.MethodPost, "/api/industry/yields")
		if len(yields) != 1 || yields[0].Body["solarSystemName"] != "SYS-ALPHA" {
			t.Fatalf("expected mining yield with solarSystemName=SYS-ALPHA, got %+v", yields)
		}
	})

	t.Run("PauseSyncOnlyStopsBackgroundUploadsButPresenceContinues", func(t *testing.T) {
		m := newMatrixArsenal(t, true, true)
		prefsPath := filepath.Join(t.TempDir(), "preferences.json")
		app := setupMatrixApp(t, m, keychain.NewMemoryStore(), prefsPath, allScopes, &matrixGhostRunner{}, nil)

		// Prime current system before pausing sync.
		app.SyncNow()
		m.resetRequests()

		app.SetSyncPaused(true)
		app.SyncNow()
		app.telemetry.Step(ctx)

		if writes := m.syncWriteRequests(); len(writes) != 0 {
			t.Fatalf("expected zero sync writes when Pause Sync is active, got %+v", writes)
		}
		pres := m.find(http.MethodPut, "/api/telemetry/presence")
		if len(pres) != 1 || pres[0].Body["status"] != "online" || pres[0].Body["solarSystemId"] != "3001" || pres[0].Body["solarSystemName"] != "SYS-ALPHA" {
			t.Fatalf("expected online presence with system fields while only Pause Sync is active, got %+v", pres)
		}
	})

	t.Run("BothPausedStopsSyncAndOnlinePresence", func(t *testing.T) {
		m := newMatrixArsenal(t, true, true)
		prefsPath := filepath.Join(t.TempDir(), "preferences.json")
		app := setupMatrixApp(t, m, keychain.NewMemoryStore(), prefsPath, allScopes, &matrixGhostRunner{}, nil)

		app.SetSyncPaused(true)
		if _, err := app.PauseTelemetryStatus("indefinite"); err != nil {
			t.Fatal(err)
		}
		m.resetRequests()

		app.SyncNow()
		app.telemetry.Step(ctx)

		if writes := m.syncWriteRequests(); len(writes) != 0 {
			t.Fatalf("expected zero sync writes when both paused, got %+v", writes)
		}
		if pres := m.find(http.MethodPut, "/api/telemetry/presence"); len(pres) != 0 {
			t.Fatalf("expected zero presence updates after paused ack when both paused, got %+v", pres)
		}
	})

	t.Run("NarrowedGrantsEnforcePerFeatureBoundaries", func(t *testing.T) {
		// telemetry:write only (without proximity:read): no presence, error reports stage and send only on approval with redaction.
		m := newMatrixArsenal(t, true, true)
		runner := &matrixGhostRunner{killErr: errors.New(`pilot "Secret Pilot" failed at /home/alice/game`)}
		prefsPath := filepath.Join(t.TempDir(), "preferences.json")
		app := setupMatrixApp(t, m, keychain.NewMemoryStore(), prefsPath, "account:read map:read killboard:write telemetry:write", runner, nil)

		app.SyncNow()
		app.telemetry.Step(ctx)

		if pres := m.find(http.MethodPut, "/api/telemetry/presence"); len(pres) != 0 {
			t.Fatalf("telemetry:write without proximity:read must not send presence, got %+v", pres)
		}
		if errs := m.find(http.MethodPost, "/api/telemetry/errors"); len(errs) != 0 {
			t.Fatalf("error reports must never auto-upload before user approval, got %+v", errs)
		}
		pending := app.errorReporter.Pending()
		if len(pending) == 0 {
			t.Fatal("expected staged error report with telemetry:write grant")
		}
		if _, err := app.SendPendingErrorReport(pending[0].ID); err != nil {
			t.Fatal(err)
		}
		sent := m.find(http.MethodPost, "/api/telemetry/errors")
		if len(sent) != 1 {
			t.Fatalf("expected 1 approved error report upload, got %d", len(sent))
		}
		summary, _ := sent[0].Body["summary"].(string)
		if strings.Contains(summary, "Secret Pilot") || strings.Contains(summary, "/home/alice") || !strings.Contains(summary, telemetry.RedactedMarker) {
			t.Fatalf("uploaded error report not properly redacted: %q", summary)
		}

		// proximity:read only (without telemetry:write): neither presence nor error reports.
		m.resetRequests()
		app2 := setupMatrixApp(t, m, keychain.NewMemoryStore(), filepath.Join(t.TempDir(), "prefs2.json"), "account:read map:read killboard:write proximity:read", runner, nil)
		app2.SyncNow()
		app2.telemetry.Step(ctx)
		if len(m.find(http.MethodPut, "/api/telemetry/presence")) != 0 {
			t.Fatal("proximity:read without telemetry:write must not send presence")
		}
		if len(app2.errorReporter.Pending()) != 0 {
			t.Fatal("proximity:read without telemetry:write must not stage error reports")
		}

		// map:read only (without map:write / killboard:write / industry:write): zero writes.
		m.resetRequests()
		app3 := setupMatrixApp(t, m, keychain.NewMemoryStore(), filepath.Join(t.TempDir(), "prefs3.json"), "account:read map:read", &matrixGhostRunner{}, nil)
		app3.SyncNow()
		if writes := m.syncWriteRequests(); len(writes) != 0 {
			t.Fatalf("map:read without write scopes must not write, got %+v", writes)
		}
	})

	t.Run("RestartPersistenceAndTimedPauseAutoResume", func(t *testing.T) {
		m := newMatrixArsenal(t, true, true)
		store := keychain.NewMemoryStore()
		prefsPath := filepath.Join(t.TempDir(), "preferences.json")
		clock := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		nowFn := func() time.Time { return clock }

		app1 := setupMatrixApp(t, m, store, prefsPath, allScopes, &matrixGhostRunner{}, nowFn)
		app1.SetSyncPaused(true)
		if _, err := app1.PauseTelemetryStatus("1h"); err != nil {
			t.Fatal(err)
		}

		// Simulate restart with fresh App reading saved preferences.json.
		m.resetRequests()
		app2 := setupMatrixApp(t, m, store, prefsPath, "", &matrixGhostRunner{}, nowFn)
		st := app2.GetState()
		if !st.Sync.Paused {
			t.Fatal("expected Sync.Paused to persist across restart")
		}
		if !st.Telemetry.Paused || st.Telemetry.PausedUntil == "" {
			t.Fatalf("expected timed Telemetry.Paused to persist across restart, got %+v", st.Telemetry)
		}
		app2.SyncNow()
		if writes := m.syncWriteRequests(); len(writes) != 0 {
			t.Fatalf("restarted app with persisted Pause Sync must not upload, got %+v", writes)
		}

		// Advance clock past 1h: timed Pause Status auto-resumes while Pause Sync stays paused.
		clock = clock.Add(61 * time.Minute)
		app2.sync.SetPaused(false)
		app2.SyncNow() // populate current system name/id
		app2.sync.SetPaused(true)
		m.resetRequests()

		app2.telemetry.Step(ctx)
		if app2.GetState().Telemetry.Paused {
			t.Fatal("expected timed Pause Status to auto-resume after expiry")
		}
		if pres := m.find(http.MethodPut, "/api/telemetry/presence"); len(pres) != 1 || pres[0].Body["status"] != "online" {
			t.Fatalf("expected online presence after timed pause expired, got %+v", pres)
		}
		app2.SyncNow()
		if writes := m.syncWriteRequests(); len(writes) != 0 {
			t.Fatalf("expected Pause Sync to stay paused after timed telemetry pause expired, got %+v", writes)
		}
	})
}
