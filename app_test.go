package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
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
