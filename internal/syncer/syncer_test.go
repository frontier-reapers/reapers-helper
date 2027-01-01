package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

type fakeProc struct{ running bool }

func (p *fakeProc) IsClientRunning() bool { return p.running }

type fakeScopes map[string]bool

func (f fakeScopes) HasScope(s string) bool { return f[s] }

type fakeGhost struct {
	listCalls   int
	listCallsA  atomic.Int32
	knownCalls  int
	mapCalls    map[string]int
	infoCalls   map[string]int
	clients     []ghost.GameClient
	listErr     error
	known       *ghost.KnownSystemsResult
	knownErr    error
	smap        *ghost.SystemMapData
	smapByID    map[string]*ghost.SystemMapData
	mapErr      error
	mapErrByID  map[string]error
	info        *ghost.SystemMapInfo
	infoByID    map[string]*ghost.SystemMapInfo
	infoErr     error
	infoErrByID map[string]error
	kills       map[string]any
	killsErr    error
	messages    map[string]any
	catalogErr  error
	callErr     error
	calls       []string
}

func (g *fakeGhost) Call(_ context.Context, _ string, command string, _ map[string]any) (map[string]any, error) {
	g.calls = append(g.calls, command)
	if g.callErr != nil {
		return nil, g.callErr
	}
	if command == "list_game_messages" {
		return g.messages, nil
	}
	if command == "list_industry" {
		return map[string]any{"modules": []any{}}, g.catalogErr
	}
	return map[string]any{}, nil
}

func (g *fakeGhost) CLI() ghost.ResolvedCLI {
	return ghost.ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true, Server: "stillness"}
}

func (g *fakeGhost) ListClients(context.Context) ([]ghost.GameClient, error) {
	g.listCalls++
	g.listCallsA.Add(1)
	if g.listErr != nil {
		return nil, g.listErr
	}
	return g.clients, nil
}

func (g *fakeGhost) ListKnownSystems(context.Context, string) (*ghost.KnownSystemsResult, error) {
	g.knownCalls++
	if g.knownErr != nil {
		return nil, g.knownErr
	}
	return g.known, nil
}

func (g *fakeGhost) GetSystemMap(_ context.Context, _ string, solarSystemID string) (*ghost.SystemMapData, error) {
	if g.mapCalls == nil {
		g.mapCalls = make(map[string]int)
	}
	g.mapCalls[solarSystemID]++
	if g.mapErr != nil {
		return nil, g.mapErr
	}
	if g.mapErrByID != nil {
		if err, ok := g.mapErrByID[solarSystemID]; ok {
			return nil, err
		}
	}
	if g.smapByID != nil {
		if v, ok := g.smapByID[solarSystemID]; ok {
			return v, nil
		}
	}
	return g.smap, nil
}

func (g *fakeGhost) GetMapInfo(_ context.Context, _ string, solarSystemID string) (*ghost.SystemMapInfo, error) {
	if g.infoCalls == nil {
		g.infoCalls = make(map[string]int)
	}
	g.infoCalls[solarSystemID]++
	if g.infoErr != nil {
		return nil, g.infoErr
	}
	if g.infoErrByID != nil {
		if err, ok := g.infoErrByID[solarSystemID]; ok {
			return nil, err
		}
	}
	if g.infoByID != nil {
		if v, ok := g.infoByID[solarSystemID]; ok {
			return v, nil
		}
	}
	return g.info, nil
}

func (g *fakeGhost) ListKillReports(_ context.Context, _ string, _ string) (map[string]any, error) {
	if g.killsErr != nil {
		return nil, g.killsErr
	}
	return g.kills, nil
}

type fakeArsenal struct {
	systems     []arsenal.GraphSystem
	conns       []arsenal.GraphConnection
	surveyErr   error
	createdSys   int
	createdSurv  int
	createdConn  int
	createdKm    int
	kmSubs       []arsenal.KillmailSubmission
	kmSubmitFn   func(arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error)
	miningLogs   []string
	miningErr    error
}

func (a *fakeArsenal) SubmitIndustryCatalog(context.Context, string, []json.RawMessage) error {
	return nil
}

func (a *fakeArsenal) SubmitMiningLog(_ context.Context, sub arsenal.MiningLogSubmission) (*arsenal.MiningLogReceipt, error) {
	if a.miningErr != nil {
		return nil, a.miningErr
	}
	a.miningLogs = append(a.miningLogs, sub.RawLog)
	return &arsenal.MiningLogReceipt{Inserted: strings.Count(sub.RawLog, "\n") + 1}, nil
}

func (a *fakeArsenal) GetWorlds(context.Context) (*arsenal.WorldCatalog, error) {
	const worldUUID = "550e8400-e29b-41d4-a716-446655440000"
	return &arsenal.WorldCatalog{
		ActiveWorldID: worldUUID,
		Version:       3,
		Items: []arsenal.WorldRecord{{
			ID:       worldUUID,
			WorldKey: "stillness:e2c8",
			Server:   "stillness",
			Era:      "2",
			Cycle:    "8",
			Active:   true,
		}},
	}, nil
}

func (a *fakeArsenal) ListSystems(context.Context, string) ([]arsenal.GraphSystem, error) {
	return a.systems, nil
}

func (a *fakeArsenal) ListConnections(context.Context, string) ([]arsenal.GraphConnection, error) {
	return a.conns, nil
}

func (a *fakeArsenal) CreateSystems(_ context.Context, _ arsenal.WorldFence, sys map[string]string, _ string) error {
	a.createdSys += len(sys)
	for name, sid := range sys {
		a.systems = append(a.systems, arsenal.GraphSystem{ID: "rec-" + sid, SolarSystemID: sid, Name: name})
	}
	return nil
}

func (a *fakeArsenal) SubmitSystemSurvey(context.Context, arsenal.WorldFence, string, arsenal.SystemSurveyRequest, string) error {
	a.createdSurv++
	if a.surveyErr != nil {
		return a.surveyErr
	}
	return nil
}

func (a *fakeArsenal) CreateConnection(_ context.Context, _ arsenal.WorldFence, req arsenal.ConnectionCreateRequest, _ string) error {
	a.createdConn++
	a.conns = append(a.conns, arsenal.GraphConnection{SourceID: req.SourceID, TargetID: req.TargetID, Type: req.Type, Status: req.Status})
	return nil
}

func (a *fakeArsenal) SubmitKillmail(_ context.Context, sub arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error) {
	a.kmSubs = append(a.kmSubs, sub)
	if a.kmSubmitFn != nil {
		return a.kmSubmitFn(sub)
	}
	a.createdKm++
	return &arsenal.KillmailSubmissionResponse{ID: "k1"}, nil
}

func TestSyncerIdleWhenClientClosedAndSyncsWhenOpen(t *testing.T) {
	proc := &fakeProc{running: false}
	jumps := 1
	planets := 5
	umbra := 1.2
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known: &ghost.KnownSystemsResult{
			Here:    ghost.KnownSystem{ID: "30000001", Name: "SYS|001", Region: "RegA"},
			Systems: []ghost.KnownSystem{{ID: "30000002", Name: "SYS|002", Region: "RegA", StargateJumps: &jumps}},
		},
		smap: &ghost.SystemMapData{SolarSystemID: "30000001", CrudeUmbra: &umbra},
		info: &ghost.SystemMapInfo{SpectralClass: "K", PlanetCount: &planets},
		kills: map[string]any{
			"reports": []any{
				map[string]any{
					"kill_id":  "km-100",
					"raw_text": "2026.06.03 14:27:45\nVictim: A\nDestroyed: B\nSystem: SYS|001\nDamage Taken: 1\nInvolved parties:\nName: C (laid the final blow)\nDamage Done: 1\nDestroyed items:\n(none)\nDropped items:\n(none)",
				},
			},
		},
	}
	ar := &fakeArsenal{}
	s := New(Options{
		ProcChecker:         proc,
		Ghost:               gh,
		Arsenal:             ar,
		Scopes:              fakeScopes{"map:read": true, "map:write": true, "killboard:write": true},
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	})
	s.SetAuthenticated(true, "Reaper One")

	// When client is closed, GhostProtocol must NOT be called at all.
	st := s.SyncOnce(context.Background())
	if st.ClientRunning || gh.listCalls != 0 {
		t.Fatalf("expected idle when client closed, got st=%+v listCalls=%d", st, gh.listCalls)
	}

	// Open client and sync once: creates 2 systems, 2 surveys (here + neighbor), 1 gate, 1 killmail.
	proc.running = true
	st = s.SyncOnce(context.Background())
	if !st.ClientRunning || st.SystemsSynced != 2 || st.SurveysSynced != 2 || st.ConnectionsSynced != 1 || st.KillmailsSynced != 1 {
		t.Fatalf("unexpected first sync status: %+v", st)
	}
	if st.ActiveWorldID != "550e8400-e29b-41d4-a716-446655440000" || st.ActiveWorldName != "stillness:e2c8" {
		t.Fatalf("unexpected active world in status: id=%q name=%q", st.ActiveWorldID, st.ActiveWorldName)
	}

	// Second immediate sync deduplicates cleanly (no redundant writes).
	st = s.SyncOnce(context.Background())
	if ar.createdSys != 2 || ar.createdSurv != 2 || ar.createdConn != 1 || ar.createdKm != 1 {
		t.Fatalf("expected deduped second sync, got counts sys=%d surv=%d conn=%d km=%d",
			ar.createdSys, ar.createdSurv, ar.createdConn, ar.createdKm)
	}

	// Logging out clears active world ID and name.
	s.SetAuthenticated(false, "")
	st = s.Status()
	if st.ActiveWorldID != "" || st.ActiveWorldName != "" {
		t.Fatalf("expected active world cleared on logout, got id=%q name=%q", st.ActiveWorldID, st.ActiveWorldName)
	}
}

func TestSyncerSurveysSurroundingSystemsAndCachesNeighbors(t *testing.T) {
	proc := &fakeProc{running: true}
	inf1, inf2, inf3 := 1, 4, 2
	planets1, planets3 := 5, 8
	umbra1 := 2.0

	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known: &ghost.KnownSystemsResult{
			Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001", Region: "RegA"},
			Systems: []ghost.KnownSystem{
				{ID: "30000002", Name: "SYS|002", Region: "RegA", Visited: false},
				{ID: "30000003", Name: "SYS|003", Region: "RegA", Visited: true},
			},
		},
		smapByID: map[string]*ghost.SystemMapData{
			"30000001": {SolarSystemID: "30000001", CrudeUmbra: &umbra1, InfestationIndex: &inf1},
			"30000002": {SolarSystemID: "30000002", InfestationIndex: &inf2},
			"30000003": {SolarSystemID: "30000003", InfestationIndex: &inf3},
		},
		infoByID: map[string]*ghost.SystemMapInfo{
			"30000001": {SpectralClass: "G", PlanetCount: &planets1},
			"30000002": {},
			"30000003": {SpectralClass: "K", PlanetCount: &planets3},
		},
	}
	ar := &fakeArsenal{}
	s := New(Options{
		ProcChecker:         proc,
		Ghost:               gh,
		Arsenal:             ar,
		Scopes:              fakeScopes{"map:read": true, "map:write": true},
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	})
	s.SetAuthenticated(true, "Reaper One")

	// First sync queries and submits surveys for Here + both surrounding systems.
	// GetSystemMap and GetMapInfo are skipped for the unvisited neighbor (30000002);
	// its region-only survey is still submitted.
	st := s.SyncOnce(context.Background())
	if st.SystemsSynced != 3 || st.SurveysSynced != 3 {
		t.Fatalf("first sync = sys:%d surv:%d, want 3/3", st.SystemsSynced, st.SurveysSynced)
	}
	if gh.mapCalls["30000001"] != 1 || gh.infoCalls["30000001"] != 1 {
		t.Fatalf("expected 1 map/info call for Here, got map=%d info=%d", gh.mapCalls["30000001"], gh.infoCalls["30000001"])
	}
	if gh.mapCalls["30000002"] != 0 || gh.infoCalls["30000002"] != 0 {
		t.Fatalf("expected 0 map / 0 info calls for unvisited neighbor, got map=%d info=%d", gh.mapCalls["30000002"], gh.infoCalls["30000002"])
	}
	if gh.mapCalls["30000003"] != 1 || gh.infoCalls["30000003"] != 1 {
		t.Fatalf("expected 1 map/info call for visited neighbor, got map=%d info=%d", gh.mapCalls["30000003"], gh.infoCalls["30000003"])
	}

	// Second sync refreshes Here only, skipping already-surveyed neighbors.
	s.SyncOnce(context.Background())
	if gh.mapCalls["30000001"] != 2 || gh.mapCalls["30000002"] != 0 || gh.mapCalls["30000003"] != 1 {
		t.Fatalf("unexpected second sync mapCalls: %+v", gh.mapCalls)
	}
	if ar.createdSurv != 3 {
		t.Fatalf("createdSurv = %d, want 3 (deduped)", ar.createdSurv)
	}

	// When an unvisited neighbor becomes visited, it is queried (including GetSystemMap and GetMapInfo) and its richer survey is submitted.
	planets2 := 6
	gh.known.Systems[0].Visited = true
	gh.infoByID["30000002"] = &ghost.SystemMapInfo{SpectralClass: "M", PlanetCount: &planets2}
	st = s.SyncOnce(context.Background())
	if gh.mapCalls["30000002"] != 1 || gh.infoCalls["30000002"] != 1 {
		t.Fatalf("expected newly visited neighbor to be queried with GetSystemMap and GetMapInfo, got map=%d info=%d", gh.mapCalls["30000002"], gh.infoCalls["30000002"])
	}
	if st.SurveysSynced != 4 || ar.createdSurv != 4 {
		t.Fatalf("expected +1 updated survey for newly visited neighbor, got status=%d created=%d", st.SurveysSynced, ar.createdSurv)
	}
}

type fakeDetector struct {
	running bool
	exePath string
}

func (d *fakeDetector) IsClientRunning() bool { return d.running }
func (d *fakeDetector) DetectClient() (bool, string) {
	return d.running, d.exePath
}

func TestSyncerResolveClientCLIAndRefreshCLI(t *testing.T) {
	det := &fakeDetector{
		running: true,
		exePath: `F:\Games\CCP\EVE Frontier\liminality\bin64\exefile.exe`,
	}
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: false}},
	}
	var resolvedFrom string
	s := New(Options{
		ProcChecker: det,
		Ghost:       gh,
		Arsenal:     &fakeArsenal{},
		Scopes:      fakeScopes{},
		ResolveClientCLI: func(exePath string) (ghost.ResolvedCLI, bool) {
			resolvedFrom = exePath
			return ghost.ResolvedCLI{
				Path:     `F:\Games\CCP\EVE Frontier\liminality\bin64\ghostprotocol.exe`,
				Exists:   true,
				Explicit: false,
				Server:   "liminality",
			}, true
		},
	})

	st := s.SyncOnce(context.Background())
	if resolvedFrom != det.exePath {
		t.Fatalf("ResolveClientCLI called with %q, want %q", resolvedFrom, det.exePath)
	}
	if !st.CLIExists || st.CLIPath != `F:\Games\CCP\EVE Frontier\liminality\bin64\ghostprotocol.exe` || st.Server != "liminality" {
		t.Fatalf("unexpected CLI status after DetectClient: %+v", st)
	}

	s.RefreshCLI(ghost.ResolvedCLI{
		Path:     `G:\Custom\ghostprotocol.exe`,
		Exists:   true,
		Explicit: true,
		Server:   "stillness",
	})
	st2 := s.Status()
	if !st2.CLIExplicit || st2.CLIPath != `G:\Custom\ghostprotocol.exe` || st2.Server != "stillness" {
		t.Fatalf("unexpected status after RefreshCLI: %+v", st2)
	}
}

func TestSyncerExponentialBackoffAndRecovery(t *testing.T) {
	proc := &fakeProc{running: true}
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known:   &ghost.KnownSystemsResult{Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001"}},
		listErr: errors.New("ghostprotocol crashed immediately"),
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s := New(Options{
		ProcChecker:            proc,
		Ghost:                  gh,
		Arsenal:                &fakeArsenal{},
		Scopes:                 fakeScopes{"map:read": true},
		PollInterval:           45 * time.Second,
		ClientCheckInterval:    15 * time.Second,
		MaxConsecutiveFailures: 5,
		BackoffInitial:         5 * time.Second,
		BackoffMax:             60 * time.Second,
		Now:                    func() time.Time { return now },
	})
	s.SetAuthenticated(true, "Reaper One")

	wantBackoffs := []int{5, 10, 20, 40}
	for idx, wantSec := range wantBackoffs {
		s.step(context.Background(), stepScheduled)
		st := s.Status()
		if st.ConsecutiveFailures != idx+1 || st.BackoffSeconds != wantSec || st.CircuitOpen {
			t.Fatalf("failure %d: got failures=%d backoff=%ds circuit=%v, want failures=%d backoff=%ds circuit=false",
				idx+1, st.ConsecutiveFailures, st.BackoffSeconds, st.CircuitOpen, idx+1, wantSec)
		}
		callsBeforeCooldown := gh.listCalls

		// Scheduled tick before backoff expires must NOT invoke GhostProtocol.
		now = now.Add(time.Duration(wantSec-1) * time.Second)
		s.step(context.Background(), stepScheduled)
		if gh.listCalls != callsBeforeCooldown {
			t.Fatalf("expected cooldown skip at %ds, listCalls went from %d to %d", wantSec-1, callsBeforeCooldown, gh.listCalls)
		}

		// Advance past backoff deadline so next scheduled step executes.
		now = now.Add(1 * time.Second)
	}

	// Recovery on next attempt clears failure counters and backoff.
	gh.listErr = nil
	s.step(context.Background(), stepScheduled)
	st := s.Status()
	if st.ConsecutiveFailures != 0 || st.BackoffSeconds != 0 || st.NextRetryAt != "" || st.CircuitOpen || st.LastError != "" {
		t.Fatalf("expected clean state after recovery, got %+v", st)
	}
}

func TestSyncerCircuitBreakerTripsAndRearms(t *testing.T) {
	proc := &fakeProc{running: true}
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known:   &ghost.KnownSystemsResult{Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001"}},
		listErr: errors.New("exit status 3221225477"),
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s := New(Options{
		ProcChecker:            proc,
		Ghost:                  gh,
		Arsenal:                &fakeArsenal{},
		Scopes:                 fakeScopes{"map:read": true},
		MaxConsecutiveFailures: 3,
		BackoffInitial:         5 * time.Second,
		BackoffMax:             60 * time.Second,
		Now:                    func() time.Time { return now },
	})
	s.SetAuthenticated(true, "Reaper One")

	for i := 0; i < 3; i++ {
		s.SyncOnce(context.Background())
	}

	st := s.Status()
	if !st.CircuitOpen || st.ConsecutiveFailures != 3 || st.MaxFailures != 3 || !strings.Contains(st.CircuitError, "3221225477") {
		t.Fatalf("expected open circuit after 3 failures, got %+v", st)
	}
	callsAtTrip := gh.listCalls

	// Neither scheduled steps nor manual SyncOnce invoke GhostProtocol while circuit is open.
	now = now.Add(5 * time.Minute)
	s.step(context.Background(), stepScheduled)
	s.SyncOnce(context.Background())
	if gh.listCalls != callsAtTrip {
		t.Fatalf("expected 0 GhostProtocol calls while circuit open, got %d -> %d", callsAtTrip, gh.listCalls)
	}

	// Fix underlying failure and re-arm.
	gh.listErr = nil
	rearmSt := s.Rearm()
	if rearmSt.CircuitOpen || rearmSt.ConsecutiveFailures != 0 || rearmSt.CircuitError != "" || rearmSt.LastError != "" {
		t.Fatalf("expected Rearm to clear circuit state, got %+v", rearmSt)
	}

	st = s.SyncOnce(context.Background())
	if st.CircuitOpen || st.ConsecutiveFailures != 0 || st.LastError != "" {
		t.Fatalf("expected healthy sync after Rearm, got %+v", st)
	}
	if gh.listCalls <= callsAtTrip {
		t.Fatalf("expected GhostProtocol calls to resume after Rearm")
	}
}

func TestSyncerPerformSyncAndSurveyFailuresTripCircuitAndBypassPollInterval(t *testing.T) {
	proc := &fakeProc{running: true}
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known: &ghost.KnownSystemsResult{
			Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001"},
			Systems: []ghost.KnownSystem{
				{ID: "30000002", Name: "SYS|002", Visited: true},
				{ID: "30000003", Name: "SYS|003", Visited: true},
				{ID: "30000004", Name: "SYS|004", Visited: true},
			},
		},
		mapErr:  errors.New("ghostprotocol call-json failed"),
		infoErr: errors.New("ghostprotocol call-json failed"),
	}
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	s := New(Options{
		ProcChecker:            proc,
		Ghost:                  gh,
		Arsenal:                &fakeArsenal{},
		Scopes:                 fakeScopes{"map:read": true, "map:write": true},
		PollInterval:           45 * time.Second,
		MaxConsecutiveFailures: 2,
		BackoffInitial:         5 * time.Second,
		BackoffMax:             60 * time.Second,
		Now:                    func() time.Time { return now },
	})
	s.SetAuthenticated(true, "Reaper One")

	// First scheduled attempt: survey loop should abort after 2 consecutive survey errors instead of hitting all 4 systems.
	s.step(context.Background(), stepScheduled)
	st := s.Status()
	if st.ConsecutiveFailures != 1 || st.BackoffSeconds != 5 || st.CircuitOpen {
		t.Fatalf("expected 1 failure with 5s backoff, got %+v", st)
	}
	if totalMapCalls := gh.mapCalls["30000001"] + gh.mapCalls["30000002"] + gh.mapCalls["30000003"] + gh.mapCalls["30000004"]; totalMapCalls != 2 {
		t.Fatalf("expected survey loop to abort after 2 consecutive errors, got %d map calls", totalMapCalls)
	}

	// Advance only by 5s (< PollInterval of 45s): retry MUST proceed because backoff governs retries.
	now = now.Add(5 * time.Second)
	s.step(context.Background(), stepScheduled)
	st = s.Status()
	if !st.CircuitOpen || st.ConsecutiveFailures != 2 {
		t.Fatalf("expected circuit open on 2nd failure after 5s backoff, got %+v", st)
	}
}

func TestSyncerRunExecutesBackoffRetriesAndStopsAtCircuitOpen(t *testing.T) {
	proc := &fakeProc{running: true}
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		listErr: errors.New("boom"),
	}
	tripped := make(chan struct{})
	s := New(Options{
		ProcChecker:            proc,
		Ghost:                  gh,
		Arsenal:                &fakeArsenal{},
		Scopes:                 fakeScopes{"map:read": true},
		PollInterval:           10 * time.Second,
		ClientCheckInterval:    10 * time.Second, // long ticker so retries come strictly from backoff timer
		MaxConsecutiveFailures: 3,
		BackoffInitial:         15 * time.Millisecond,
		BackoffMax:             40 * time.Millisecond,
		OnStatus: func(st Status) {
			if st.CircuitOpen {
				select {
				case <-tripped:
				default:
					close(tripped)
				}
			}
		},
	})
	s.SetAuthenticated(true, "Reaper One")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()

	select {
	case <-tripped:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Run loop to trip circuit; status=%+v listCalls=%d", s.Status(), gh.listCallsA.Load())
	}

	callsAtTrip := gh.listCallsA.Load()
	time.Sleep(80 * time.Millisecond)
	if got := gh.listCallsA.Load(); got != callsAtTrip {
		t.Fatalf("expected no extra ListClients calls after circuit tripped, got %d -> %d", callsAtTrip, got)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not exit on cancel")
	}
}

func TestSyncerSurveyErrorIncludesSystemContextAndPreservesWorldChanged(t *testing.T) {
	t.Run("surfaces system identity and APIError payload in LastError", func(t *testing.T) {
		proc := &fakeProc{running: true}
		infest := 99
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known: &ghost.KnownSystemsResult{
				Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001", Region: "RegA"},
			},
			smap: &ghost.SystemMapData{SolarSystemID: "30000001", InfestationIndex: &infest},
		}
		ars := &fakeArsenal{
			systems: []arsenal.GraphSystem{{ID: "rec-1", SolarSystemID: "30000001", Name: "SYS|001"}},
			surveyErr: &arsenal.APIError{
				StatusCode:  400,
				Code:        "invalid_infestation_index",
				Raw:         `{"error":"invalid_infestation_index"}`,
				Method:      "POST",
				Path:        "/api/systems/rec-1/surveys",
				RequestBody: `{"infestation_index":99,"region_name":"RegA"}`,
			},
		}
		s := New(Options{
			ProcChecker: proc,
			Ghost:       gh,
			Arsenal:     ars,
			Scopes:      fakeScopes{"map:read": true, "map:write": true},
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		for _, substr := range []string{
			"survey SYS|001 (30000001)",
			"invalid_infestation_index",
			"[POST /api/systems/rec-1/surveys]",
			`{"infestation_index":99,"region_name":"RegA"}`,
		} {
			if !strings.Contains(st.LastError, substr) {
				t.Errorf("LastError %q missing %q", st.LastError, substr)
			}
		}
	})

	t.Run("preserves IsWorldChanged detection across wrapped survey error", func(t *testing.T) {
		proc := &fakeProc{running: true}
		infest := 1
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known: &ghost.KnownSystemsResult{
				Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001"},
				Systems: []ghost.KnownSystem{
					{ID: "30000002", Name: "SYS|002"},
					{ID: "30000003", Name: "SYS|003"},
				},
			},
			smap: &ghost.SystemMapData{InfestationIndex: &infest},
		}
		ars := &fakeArsenal{
			systems: []arsenal.GraphSystem{
				{ID: "rec-1", SolarSystemID: "30000001", Name: "SYS|001"},
				{ID: "rec-2", SolarSystemID: "30000002", Name: "SYS|002"},
				{ID: "rec-3", SolarSystemID: "30000003", Name: "SYS|003"},
			},
			surveyErr: &arsenal.APIError{
				StatusCode: 409,
				Code:       "world_changed",
				Raw:        `{"error":"world_changed"}`,
				Method:     "POST",
				Path:       "/api/systems/rec-1/surveys",
			},
		}
		s := New(Options{
			ProcChecker: proc,
			Ghost:       gh,
			Arsenal:     ars,
			Scopes:      fakeScopes{"map:read": true, "map:write": true},
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		if ars.createdSurv != 1 {
			t.Fatalf("expected survey loop to abort immediately on world_changed (1 call), got %d calls", ars.createdSurv)
		}
		if !strings.Contains(st.LastError, "world_changed") {
			t.Errorf("expected LastError to mention world_changed, got %q", st.LastError)
		}
	})
}

func newKillSyncer(gh *fakeGhost, ar *fakeArsenal, scopes fakeScopes) *Syncer {
	s := New(Options{
		ProcChecker:         &fakeProc{running: true},
		Ghost:               gh,
		Arsenal:             ar,
		Scopes:              scopes,
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
	})
	s.SetAuthenticated(true, "Reaper One")
	return s
}

func TestSyncerShowsUnmappedKillSchemasInStatus(t *testing.T) {
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		kills: map[string]any{"kills": []any{
			map[string]any{"id": "weird-1", "when": "yesterday", "victim": map[string]any{"name": "A"}},
		}},
	}
	s := newKillSyncer(gh, &fakeArsenal{}, fakeScopes{"killboard:write": true})
	st := s.SyncOnce(context.Background())
	if len(st.UnmappedKills) == 0 {
		t.Fatalf("expected unmapped kill reports in status, got %+v", st)
	}
	u := st.UnmappedKills[0]
	if u.Kind != "kills" || u.Signature == "" || !strings.Contains(u.Sample, "weird-1") || !strings.Contains(st.KillmailNote, "unmapped") {
		t.Fatalf("unexpected unmapped detail: %+v note=%q", u, st.KillmailNote)
	}
	if again := s.SyncOnce(context.Background()); len(again.UnmappedKills) == 0 {
		t.Fatalf("unmapped reports must stay visible across polls")
	}
}

func TestSyncerLogsMiningListingOutcome(t *testing.T) {
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })

	gh := &fakeGhost{messages: map[string]any{"messages": []any{
		map[string]any{"time": float64(1781000000), "text": "You mined <b>24</b> units of Inkstone"},
		map[string]any{"text": "You mined 18 units of Peridotite"}, // No timestamp, so not eligible for upload.
		map[string]any{"time": float64(1781000006), "text": "Warp declined"},
	}}}
	s := newKillSyncer(gh, &fakeArsenal{}, fakeScopes{"industry:write": true})
	s.syncMining(t.Context(), "Reaper One")
	if got := output.String(); !strings.Contains(got, "list_game_messages succeeded: 2 mining, 1 other (1 eligible for upload)") ||
		strings.Contains(got, "Inkstone") || strings.Contains(got, "Warp declined") {
		t.Fatalf("unexpected success log: %s", got)
	}

	output.Reset()
	gh.messages = map[string]any{"messages": []any{}}
	s.syncMining(t.Context(), "Reaper One")
	if got := output.String(); !strings.Contains(got, "list_game_messages succeeded: 0 mining, 0 other (0 eligible for upload)") {
		t.Fatalf("unexpected empty result log: %s", got)
	}

	output.Reset()
	gh.callErr = errors.New("listing failed")
	s.syncMining(t.Context(), "Reaper One")
	if got := output.String(); !strings.Contains(got, "list_game_messages failed") || !strings.Contains(got, "listing failed") {
		t.Fatalf("unexpected failure log: %s", got)
	}
}

func TestSyncerPushesMiningLogsOnceAndReportsFailures(t *testing.T) {
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		messages: map[string]any{"messages": []any{
			map[string]any{"time": float64(1781000000), "kind": "info", "text": "You mined 24 units of Inkstone"},
			map[string]any{"time": float64(1781000005), "kind": "info", "text": "You mined 18 units of Peridotite"},
			map[string]any{"time": float64(1781000006), "kind": "info", "text": "Warp declined"},
		}},
	}
	ar := &fakeArsenal{}
	s := newKillSyncer(gh, ar, fakeScopes{"industry:write": true})
	st := s.SyncOnce(context.Background())
	if st.MiningSynced != 2 || len(ar.miningLogs) != 1 || !strings.Contains(ar.miningLogs[0], "(mining) You mined 24 units of Inkstone") {
		t.Fatalf("mining not pushed: st=%+v logs=%v", st, ar.miningLogs)
	}

	// Same window again only resubmits the boundary second (server dedupes); the older line is not resent.
	s.SyncOnce(context.Background())
	if len(ar.miningLogs) != 2 || strings.Contains(ar.miningLogs[1], "Inkstone") {
		t.Fatalf("expected only the newest-second line to be resent, got %v", ar.miningLogs)
	}

	// A failed upload leaves the watermark alone and surfaces a note.
	ar.miningErr = errors.New("boom")
	failing := newKillSyncer(gh, ar, fakeScopes{"industry:write": true})
	st = failing.SyncOnce(context.Background())
	if st.MiningSynced != 0 || !strings.Contains(st.MiningNote, "boom") {
		t.Fatalf("upload failure not surfaced: %+v", st)
	}

	// Without the scope Ghost is never asked for messages.
	gh.calls = nil
	newKillSyncer(gh, &fakeArsenal{}, fakeScopes{}).SyncOnce(context.Background())
	if len(gh.calls) != 0 {
		t.Fatalf("list_game_messages must not run without industry:write, calls=%v", gh.calls)
	}
}

func TestIndustryCatalogHonorsPauseAndDoesNotTripSync(t *testing.T) {
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		messages: map[string]any{"messages": []any{
			map[string]any{"time": float64(1781000000), "kind": "info", "text": "You mined 24 units of Inkstone"},
		}},
		catalogErr: errors.New("list_industry unavailable"),
	}
	s := newKillSyncer(gh, &fakeArsenal{}, fakeScopes{"industry:write": true})
	s.SetPaused(true)
	s.SyncOnce(t.Context())
	if len(gh.calls) != 0 {
		t.Fatalf("paused sync made unexpected GhostProtocol calls: %v", gh.calls)
	}
	s.SetPaused(false)
	st := s.SyncOnce(t.Context())
	if st.MiningSynced != 1 || st.ConsecutiveFailures != 0 || st.CircuitOpen {
		t.Fatalf("catalog error changed normal sync: %+v", st)
	}
	s.SyncOnce(t.Context())
	if strings.Count(strings.Join(gh.calls, " "), "list_industry") != 1 {
		t.Fatalf("catalog retried during backoff or was never polled: %v", gh.calls)
	}
}

func TestSyncerKillReportListingClassificationAndRecovery(t *testing.T) {
	type capturedErr struct {
		category string
		code     string
		summary  string
		detail   map[string]any
	}
	validKills := map[string]any{
		"reports": []any{
			map[string]any{
				"kill_id":  "km-recover-1",
				"raw_text": "2026.06.03 14:27:45\nVictim: A\nDestroyed: B\nSystem: SYS|001\nDamage Taken: 1\nInvolved parties:\nName: C (laid the final blow)\nDamage Done: 1\nDestroyed items:\n(none)\nDropped items:\n(none)",
			},
		},
	}

	newHarness := func(gh *fakeGhost, ar *fakeArsenal) (*Syncer, *[]capturedErr) {
		var errs []capturedErr
		s := New(Options{
			ProcChecker:         &fakeProc{running: true},
			Ghost:               gh,
			Arsenal:             ar,
			Scopes:              fakeScopes{"killboard:write": true},
			PollInterval:        30 * time.Second,
			ClientCheckInterval: 10 * time.Second,
			OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
				errs = append(errs, capturedErr{category: category, code: errorCode, summary: summary, detail: detail})
			},
		})
		s.SetAuthenticated(true, "Reaper One")
		return s, &errs
	}

	t.Run("parent cancellation exits quietly without diagnostics", func(t *testing.T) {
		gh := &fakeGhost{
			clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			killsErr: context.Canceled,
		}
		ar := &fakeArsenal{}
		s, errs := newHarness(gh, ar)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.syncKillmails(ctx, "Reaper One")
		if len(*errs) != 0 {
			t.Fatalf("expected 0 diagnostics on parent cancellation, got %+v", *errs)
		}
		if ar.createdKm != 0 {
			t.Fatalf("expected 0 submitted kills, got %d", ar.createdKm)
		}
	})

	t.Run("per-call deadline and unclassified exit report immediately and recover on later tick", func(t *testing.T) {
		cases := []struct {
			name      string
			err       error
			wantClass string
		}{
			{"per-call deadline", context.DeadlineExceeded, "call_deadline_exceeded"},
			{"unclassified exit", errors.New("ghostprotocol call-json failed: exit status 1"), "command_error"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gh := &fakeGhost{
					clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
					kills:    validKills,
					killsErr: tc.err,
				}
				ar := &fakeArsenal{}
				s, errs := newHarness(gh, ar)

				st := s.SyncOnce(context.Background())
				if st.KillmailsSynced != 0 || ar.createdKm != 0 || !strings.Contains(st.KillmailNote, "deferred") {
					t.Fatalf("expected deferred killmail sync without false success, got st=%+v created=%d", st, ar.createdKm)
				}
				if len(*errs) == 0 {
					t.Fatalf("expected staged diagnostic for %s", tc.name)
				}
				for _, e := range *errs {
					if e.code != "list_kill_reports_failed" || e.detail["failure_class"] != tc.wantClass {
						t.Fatalf("unexpected diagnostic for %s: %+v", tc.name, e)
					}
				}

				// Recovery tick submits the pending kill once; a second healthy tick deduplicates it.
				gh.killsErr = nil
				st = s.SyncOnce(context.Background())
				if st.KillmailsSynced != 1 || ar.createdKm != 1 || st.KillmailNote != "" {
					t.Fatalf("expected 1 submitted kill after recovery, got st=%+v created=%d", st, ar.createdKm)
				}
				s.SyncOnce(context.Background())
				if ar.createdKm != 1 {
					t.Fatalf("expected deduplicated killmail submission, got %d", ar.createdKm)
				}
			})
		}
	})

	t.Run("pipe timeout is gated behind 15m incident and cancels on recovery", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
		gh := &fakeGhost{
			clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			kills:    validKills,
			killsErr: syntheticPipeTimeoutErr(),
		}
		ar := &fakeArsenal{}
		var errs []capturedErr
		s := New(Options{
			ProcChecker:         &fakeProc{running: true},
			Ghost:               gh,
			Arsenal:             ar,
			Scopes:              fakeScopes{"killboard:write": true},
			PollInterval:        30 * time.Second,
			ClientCheckInterval: 10 * time.Second,
			Now:                 clk.Now,
			AfterFunc:           clk.AfterFunc,
			OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
				errs = append(errs, capturedErr{category: category, code: errorCode, summary: summary, detail: detail})
			},
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		if st.KillmailsSynced != 0 || ar.createdKm != 0 || !strings.Contains(st.KillmailNote, "deferred") {
			t.Fatalf("expected deferred killmail sync, got st=%+v created=%d", st, ar.createdKm)
		}
		if len(errs) != 0 || clk.ActiveTimers() != 1 {
			t.Fatalf("expected 0 immediate diagnostics and 1 timer, got errs=%+v timers=%d", errs, clk.ActiveTimers())
		}

		// Recovery before 15m submits pending kill and cancels timer without staging.
		clk.Advance(5 * time.Minute)
		gh.killsErr = nil
		st = s.SyncOnce(context.Background())
		if st.KillmailsSynced != 1 || ar.createdKm != 1 || st.KillmailNote != "" {
			t.Fatalf("expected 1 submitted kill after recovery, got st=%+v created=%d", st, ar.createdKm)
		}
		clk.Advance(20 * time.Minute)
		if len(errs) != 0 || clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on recovery with 0 diagnostics, got errs=%+v timers=%d", errs, clk.ActiveTimers())
		}

		// Persistent pipe timeout across 15m stages exactly one redacted report.
		gh.killsErr = syntheticPipeTimeoutErr()
		s.SyncOnce(context.Background())
		clk.Advance(14*time.Minute + 59*time.Second)
		s.SyncOnce(context.Background())
		if len(errs) != 0 {
			t.Fatalf("expected 0 diagnostics before 15m boundary, got %+v", errs)
		}
		clk.Advance(1 * time.Second)
		if len(errs) != 1 {
			t.Fatalf("expected 1 staged diagnostic at 15m, got %+v", errs)
		}
		e := errs[0]
		if e.category != "killmail" || e.code != "list_kill_reports_failed" || e.detail["failure_class"] != "pipe_error:timeout" || e.detail["failed_attempts"] != 2 || e.detail["elapsed_seconds"] != 900 {
			t.Fatalf("unexpected staged killmail timeout diagnostic: %+v", e)
		}
		for _, forbidden := range []string{"Reaper One", "4242", "--character", "--program"} {
			if strings.Contains(e.summary, forbidden) {
				t.Fatalf("staged killmail summary leaked %q: %q", forbidden, e.summary)
			}
		}
	})

	t.Run("confirmed unavailable client defers quietly without staging malformed diagnostic", func(t *testing.T) {
		gh := &fakeGhost{
			clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			killsErr: &ghost.ProtocolError{Code: "no_client", Reason: "not_running"},
		}
		ar := &fakeArsenal{}
		s, errs := newHarness(gh, ar)
		st := s.SyncOnce(context.Background())
		if len(*errs) != 0 {
			t.Fatalf("expected 0 diagnostics for unavailable client, got %+v", *errs)
		}
		if !strings.Contains(st.KillmailNote, "unavailable") {
			t.Fatalf("expected unavailable note, got %q", st.KillmailNote)
		}
	})
}

func TestSyncerMiningListingClassificationAndRecovery(t *testing.T) {
	type capturedErr struct {
		category string
		code     string
		detail   map[string]any
	}
	sampleMessages := map[string]any{"messages": []any{
		map[string]any{"time": float64(1781000100), "kind": "info", "text": "You mined 30 units of Inkstone"},
	}}
	newHarness := func(gh *fakeGhost, ar *fakeArsenal) (*Syncer, *[]capturedErr) {
		var errs []capturedErr
		s := New(Options{
			ProcChecker:         &fakeProc{running: true},
			Ghost:               gh,
			Arsenal:             ar,
			Scopes:              fakeScopes{"industry:write": true},
			PollInterval:        30 * time.Second,
			ClientCheckInterval: 10 * time.Second,
			OnCollectionError: func(category, errorCode, _ string, detail map[string]any) {
				errs = append(errs, capturedErr{category: category, code: errorCode, detail: detail})
			},
		})
		s.SetAuthenticated(true, "Reaper One")
		return s, &errs
	}

	t.Run("parent cancellation exits quietly without staging diagnostics", func(t *testing.T) {
		gh := &fakeGhost{
			clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			messages: sampleMessages,
			callErr:  context.Canceled,
		}
		ar := &fakeArsenal{}
		s, errs := newHarness(gh, ar)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.syncMining(ctx, "Reaper One")
		if len(*errs) != 0 || len(ar.miningLogs) != 0 {
			t.Fatalf("expected quiet exit on parent cancellation, errs=%+v logs=%v", *errs, ar.miningLogs)
		}
	})

	t.Run("per-call deadline and unexpected failure report immediately and preserve pending mining", func(t *testing.T) {
		cases := []struct {
			name      string
			err       error
			wantClass string
		}{
			{"per-call deadline", context.DeadlineExceeded, "call_deadline_exceeded"},
			{"unexpected failure", errors.New("ghostprotocol call-json failed: exit status 1"), "command_error"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				gh := &fakeGhost{
					clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
					messages: sampleMessages,
					callErr:  tc.err,
				}
				ar := &fakeArsenal{}
				s, errs := newHarness(gh, ar)

				st := s.SyncOnce(context.Background())
				if st.MiningSynced != 0 || len(ar.miningLogs) != 0 || !strings.Contains(st.MiningNote, "deferred") {
					t.Fatalf("expected deferred mining sync, got st=%+v logs=%v", st, ar.miningLogs)
				}
				if len(*errs) != 1 || (*errs)[0].code != "list_game_messages_failed" || (*errs)[0].detail["failure_class"] != tc.wantClass {
					t.Fatalf("unexpected diagnostics for %s: %+v", tc.name, *errs)
				}

				// Recovery submits pending mining cycles once and clears note.
				gh.callErr = nil
				st = s.SyncOnce(context.Background())
				if st.MiningSynced != 1 || len(ar.miningLogs) != 1 || st.MiningNote != "" {
					t.Fatalf("expected 1 submitted mining cycle on recovery, got st=%+v logs=%v", st, ar.miningLogs)
				}
			})
		}
	})

	t.Run("pipe timeout is gated behind 15m incident and cancels on recovery", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
		gh := &fakeGhost{
			clients:  []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			messages: sampleMessages,
			callErr:  syntheticPipeTimeoutErr(),
		}
		ar := &fakeArsenal{}
		var errs []struct {
			category string
			code     string
			summary  string
			detail   map[string]any
		}
		s := New(Options{
			ProcChecker:         &fakeProc{running: true},
			Ghost:               gh,
			Arsenal:             ar,
			Scopes:              fakeScopes{"industry:write": true},
			PollInterval:        30 * time.Second,
			ClientCheckInterval: 10 * time.Second,
			Now:                 clk.Now,
			AfterFunc:           clk.AfterFunc,
			OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
				errs = append(errs, struct {
					category string
					code     string
					summary  string
					detail   map[string]any
				}{category: category, code: errorCode, summary: summary, detail: detail})
			},
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		if st.MiningSynced != 0 || len(ar.miningLogs) != 0 || !strings.Contains(st.MiningNote, "deferred") {
			t.Fatalf("expected deferred mining sync, got st=%+v logs=%v", st, ar.miningLogs)
		}
		if len(errs) != 0 || clk.ActiveTimers() != 1 {
			t.Fatalf("expected 0 immediate diagnostics and 1 timer, got errs=%+v timers=%d", errs, clk.ActiveTimers())
		}

		// Recovery before 15m submits pending mining and cancels timer.
		clk.Advance(5 * time.Minute)
		gh.callErr = nil
		st = s.SyncOnce(context.Background())
		if st.MiningSynced != 1 || len(ar.miningLogs) != 1 || st.MiningNote != "" {
			t.Fatalf("expected 1 submitted mining cycle on recovery, got st=%+v logs=%v", st, ar.miningLogs)
		}
		clk.Advance(20 * time.Minute)
		if len(errs) != 0 || clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on recovery with 0 diagnostics, got errs=%+v timers=%d", errs, clk.ActiveTimers())
		}

		// Persistent pipe timeout across 15m stages exactly one redacted report.
		gh.callErr = syntheticPipeTimeoutErr()
		s.SyncOnce(context.Background())
		clk.Advance(14*time.Minute + 59*time.Second)
		s.SyncOnce(context.Background())
		if len(errs) != 0 {
			t.Fatalf("expected 0 diagnostics before 15m boundary, got %+v", errs)
		}
		clk.Advance(1 * time.Second)
		if len(errs) != 1 {
			t.Fatalf("expected 1 staged diagnostic at 15m, got %+v", errs)
		}
		e := errs[0]
		if e.category != "mining" || e.code != "list_game_messages_failed" || e.detail["failure_class"] != "pipe_error:timeout" || e.detail["failed_attempts"] != 2 || e.detail["elapsed_seconds"] != 900 {
			t.Fatalf("unexpected staged mining timeout diagnostic: %+v", e)
		}
		for _, forbidden := range []string{"Reaper One", "4242", "--character", "--program"} {
			if strings.Contains(e.summary, forbidden) {
				t.Fatalf("staged mining summary leaked %q: %q", forbidden, e.summary)
			}
		}
	})
}

func TestSyncerUnmappedKillReportWithoutFinalBlowDeduplicatesAndDoesNotBlockValidReports(t *testing.T) {
	type capturedErr struct {
		code    string
		summary string
		detail  map[string]any
	}
	var errs []capturedErr
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		kills: map[string]any{
			"kills": []any{
				map[string]any{
					"kill_id":      "km-no-fb-1",
					"kill_time":    float64(1781000000),
					"system":       "SYS|001",
					"victim":       map[string]any{"name": "SecretVictim", "ship": "Reiver", "damage_taken": float64(50)},
					"attackers":    []any{map[string]any{"name": "SecretAttacker", "damage": float64(50), "final_blow": false}},
					"items":        []any{},
					"damage_taken": float64(50),
				},
				map[string]any{
					"kill_id":      "km-valid-1",
					"kill_time":    float64(1781000010),
					"system":       "SYS|001",
					"victim":       map[string]any{"name": "VictimValid", "ship": "Reiver", "damage_taken": float64(50)},
					"attackers":    []any{map[string]any{"character_id": json.Number("0"), "ship": "Grave Wright", "damage": float64(50), "final_blow": true}},
					"items":        []any{},
					"damage_taken": float64(50),
				},
				map[string]any{
					"kill_id":   "km-no-fb-identity",
					"kill_time": float64(1781000020),
					"system":    "SYS|001",
					"victim":    map[string]any{"name": "VictimNoIdentity", "ship": "Reiver", "damage_taken": float64(50)},
					"attackers": []any{map[string]any{"character_id": json.Number("42"), "ship": "Reiver", "final_blow": true}},
				},
			},
		},
	}
	ar := &fakeArsenal{}
	s := New(Options{
		ProcChecker:         &fakeProc{running: true},
		Ghost:               gh,
		Arsenal:             ar,
		Scopes:              fakeScopes{"killboard:write": true},
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
		OnCollectionError: func(_, errorCode, summary string, detail map[string]any) {
			errs = append(errs, capturedErr{code: errorCode, summary: summary, detail: detail})
		},
	})
	s.SetAuthenticated(true, "Reaper One")

	// Submit the NPC loss; the two incomplete reports stay local.
	st := s.SyncOnce(context.Background())
	if st.KillmailsSynced != 1 || ar.createdKm != 1 {
		t.Fatalf("expected only valid killmail submitted once, got st=%+v created=%d", st, ar.createdKm)
	}
	if len(errs) != 0 {
		t.Fatalf("missing final-blow data must not be reported remotely, got %+v", errs)
	}

	// Second tick with same unmapped report must not flood diagnostics or resubmit valid report.
	s.SyncOnce(context.Background())
	if len(errs) != 0 || ar.createdKm != 1 {
		t.Fatalf("expected no diagnostic and no resubmission on repeat tick, errs=%d created=%d", len(errs), ar.createdKm)
	}
}

type stubGhostRunner struct {
	fn func(name string, args []string, stdin []byte) ([]byte, []byte, error)
}

func (r stubGhostRunner) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	return r.fn(name, args, stdin)
}

func TestSyncerClassifiesRealPipeTimeoutEnvelopeForKillmailAndMining(t *testing.T) {
	const liveEnvelope = `{"data":{"code":"pipe_error","detail":{"pid":3688,"reason":"timeout"}},"message":"pipe to client pid 3688 failed: no reply before the deadline"}`
	runner := stubGhostRunner{fn: func(_ string, args []string, _ []byte) ([]byte, []byte, error) {
		for _, a := range args {
			if a == "list" {
				return []byte(`[{"character_id":"c1","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
			}
		}
		return nil, []byte(liveEnvelope), errors.New("exit status 1")
	}}
	gh := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
	clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))

	type capturedErr struct {
		category string
		code     string
		detail   map[string]any
	}
	var errs []capturedErr
	s := New(Options{
		ProcChecker:         &fakeProc{running: true},
		Ghost:               gh,
		Arsenal:             &fakeArsenal{},
		Scopes:              fakeScopes{"killboard:write": true, "industry:write": true},
		PollInterval:        30 * time.Second,
		ClientCheckInterval: 10 * time.Second,
		Now:                 clk.Now,
		AfterFunc:           clk.AfterFunc,
		OnCollectionError: func(category, errorCode, _ string, detail map[string]any) {
			errs = append(errs, capturedErr{category: category, code: errorCode, detail: detail})
		},
	})
	s.SetAuthenticated(true, "Reaper One")

	s.SyncOnce(context.Background())
	if len(errs) != 0 {
		t.Fatalf("expected 0 immediate diagnostics for live pipe_timeout envelope, got %+v", errs)
	}
	clk.Advance(14*time.Minute + 59*time.Second)
	if len(errs) != 0 {
		t.Fatalf("expected 0 diagnostics before 15m boundary, got %+v", errs)
	}
	clk.Advance(1 * time.Second)
	if len(errs) != 2 {
		t.Fatalf("expected 2 diagnostics (killmail, mining) at 15m, got %+v", errs)
	}
	gotCodes := map[string]string{}
	for _, e := range errs {
		if e.detail["failure_class"] != "pipe_error:timeout" {
			t.Fatalf("expected failure_class=pipe_error:timeout for %s/%s, got %#v", e.category, e.code, e.detail)
		}
		gotCodes[e.category] = e.code
	}
	if gotCodes["killmail"] != "list_kill_reports_failed" || gotCodes["mining"] != "list_game_messages_failed" {
		t.Fatalf("unexpected error codes: %+v", gotCodes)
	}
}

func TestSyncerSkipsUnvisitedDetailAndIgnoresUnknownSystemWithoutTrippingCircuit(t *testing.T) {
	unknownErr := func(sid string) error {
		return &ghost.ProtocolError{
			Code:   "game_error",
			Reason: "unknown_system",
			Err:    errors.New(`ghostprotocol call-json failed: {"code":-32000,"data":{"code":"game_error","detail":{"reason":"unknown_system","solar_system_id":` + sid + `}},"message":"The map shows nothing for that solar system: you have not visited it"}`),
		}
	}

	t.Run("unvisited neighbors skip GhostProtocol detail calls and submit region only", func(t *testing.T) {
		umbra := 1.0
		planets := 4
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known: &ghost.KnownSystemsResult{
				Here: ghost.KnownSystem{ID: "30019700", Name: "J51|221", Region: "RegA"},
				Systems: []ghost.KnownSystem{
					{ID: "30019798", Name: "Y9I|221", Region: "RegA", Visited: false},
					{ID: "30019790", Name: "JSN|121", Region: "RegA", Visited: false},
				},
			},
			smap: &ghost.SystemMapData{SolarSystemID: "30019700", CrudeUmbra: &umbra},
			info: &ghost.SystemMapInfo{SpectralClass: "G", PlanetCount: &planets},
			mapErrByID: map[string]error{
				"30019798": unknownErr("30019798"),
				"30019790": unknownErr("30019790"),
			},
		}
		ar := &fakeArsenal{}
		var errCount int
		s := New(Options{
			ProcChecker:            &fakeProc{running: true},
			Ghost:                  gh,
			Arsenal:                ar,
			Scopes:                 fakeScopes{"map:read": true, "map:write": true},
			MaxConsecutiveFailures: 2,
			OnCollectionError: func(_, _, _ string, _ map[string]any) {
				errCount++
			},
		})
		s.SetAuthenticated(true, "Reaper One")

		for i := 0; i < 3; i++ {
			st := s.SyncOnce(context.Background())
			if st.CircuitOpen || st.ConsecutiveFailures != 0 || st.LastError != "" {
				t.Fatalf("sync %d unexpectedly failed: %+v", i+1, st)
			}
		}
		if gh.mapCalls["30019798"] != 0 || gh.mapCalls["30019790"] != 0 || gh.infoCalls["30019798"] != 0 || gh.infoCalls["30019790"] != 0 {
			t.Fatalf("expected 0 GhostProtocol detail calls for unvisited neighbors, got map=%v info=%v", gh.mapCalls, gh.infoCalls)
		}
		if errCount != 0 {
			t.Fatalf("expected 0 collection errors, got %d", errCount)
		}
		if ar.createdSurv != 3 {
			t.Fatalf("expected 3 surveys submitted (Here + 2 region-only neighbors), got %d", ar.createdSurv)
		}
	})

	t.Run("unknown_system on visited-flagged neighbor is non-fatal", func(t *testing.T) {
		umbra := 1.0
		planets := 4
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known: &ghost.KnownSystemsResult{
				Here: ghost.KnownSystem{ID: "30019700", Name: "J51|221", Region: "RegA"},
				Systems: []ghost.KnownSystem{
					{ID: "30019798", Name: "Y9I|221", Region: "RegA", Visited: true},
					{ID: "30019790", Name: "JSN|121", Region: "RegA", Visited: true},
				},
			},
			smap: &ghost.SystemMapData{SolarSystemID: "30019700", CrudeUmbra: &umbra},
			info: &ghost.SystemMapInfo{SpectralClass: "G", PlanetCount: &planets},
			mapErrByID: map[string]error{
				"30019798": unknownErr("30019798"),
				"30019790": unknownErr("30019790"),
			},
			infoErrByID: map[string]error{
				"30019798": unknownErr("30019798"),
				"30019790": unknownErr("30019790"),
			},
		}
		ar := &fakeArsenal{}
		var errCount int
		s := New(Options{
			ProcChecker:            &fakeProc{running: true},
			Ghost:                  gh,
			Arsenal:                ar,
			Scopes:                 fakeScopes{"map:read": true, "map:write": true},
			MaxConsecutiveFailures: 2,
			OnCollectionError: func(_, _, _ string, _ map[string]any) {
				errCount++
			},
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		if st.CircuitOpen || st.ConsecutiveFailures != 0 || st.LastError != "" {
			t.Fatalf("expected non-fatal unknown_system, got %+v", st)
		}
		if errCount != 0 {
			t.Fatalf("expected 0 collection errors for unknown_system, got %d", errCount)
		}
	})

	t.Run("unvisited region-only neighbors do not mask Here GhostProtocol failure or clear timeout incident", func(t *testing.T) {
		clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known: &ghost.KnownSystemsResult{
				Here: ghost.KnownSystem{ID: "30019700", Name: "J51|221", Region: "RegA"},
				Systems: []ghost.KnownSystem{
					{ID: "30019798", Name: "Y9I|221", Region: "RegA", Visited: false},
					{ID: "30019790", Name: "JSN|121", Region: "RegA", Visited: false},
				},
			},
			mapErrByID: map[string]error{
				"30019700": syntheticPipeTimeoutErr(),
			},
			infoErrByID: map[string]error{
				"30019700": syntheticPipeTimeoutErr(),
			},
		}
		s := New(Options{
			ProcChecker:            &fakeProc{running: true},
			Ghost:                  gh,
			Arsenal:                &fakeArsenal{},
			Scopes:                 fakeScopes{"map:read": true, "map:write": true},
			MaxConsecutiveFailures: 5,
			Now:                    clk.Now,
			AfterFunc:              clk.AfterFunc,
		})
		s.SetAuthenticated(true, "Reaper One")

		st := s.SyncOnce(context.Background())
		if st.ConsecutiveFailures != 1 || st.LastError == "" {
			t.Fatalf("expected Here pipe timeout to record failure, got %+v", st)
		}
		if clk.ActiveTimers() != 1 {
			t.Fatalf("expected survey timeout incident timer to remain active, got %d", clk.ActiveTimers())
		}
	})
}

func TestSyncerForwardsKillmailAttributionAndBacksOffOn429(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var reported []string
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known:   &ghost.KnownSystemsResult{Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001"}},
		messages: map[string]any{"messages": []any{
			map[string]any{"time": float64(1781000000), "kind": "info", "text": "You mined 24 units of Inkstone"},
		}},
		kills: map[string]any{
			"kills": []any{
				map[string]any{
					"kill_id":           "km-1",
					"kill_time":         float64(1798501045),
					"solar_system_name": "J51|221",
					"victim_id":         float64(2001),
					"victim_name":       "Herkules",
					"victim_ship":       "Reiver",
					"damage_taken":      float64(100),
					"attackers": []any{
						map[string]any{"character_id": float64(1001), "name": "Morgoth", "damage": float64(100), "final_blow": true},
					},
					"items": []any{},
				},
				map[string]any{
					"kill_id":           "km-2",
					"kill_time":         float64(1798501046),
					"solar_system_name": "J51|221",
					"victim_id":         float64(2002),
					"victim_name":       "OtherV",
					"victim_ship":       "Reiver",
					"damage_taken":      float64(100),
					"attackers": []any{
						map[string]any{"character_id": float64(1001), "name": "Morgoth", "damage": float64(100), "final_blow": true},
					},
					"items": []any{},
				},
				map[string]any{
					"kill_id":           "km-3",
					"kill_time":         float64(1798501047),
					"solar_system_name": "J51|221",
					"victim_id":         float64(2003),
					"victim_name":       "ThirdV",
					"victim_ship":       "Reiver",
					"damage_taken":      float64(100),
					"attackers": []any{
						map[string]any{"character_id": float64(1001), "name": "Morgoth", "damage": float64(100), "final_blow": true},
					},
					"items": []any{},
				},
			},
		},
	}

	attempt := 0
	ar := &fakeArsenal{
		kmSubmitFn: func(sub arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error) {
			attempt++
			if attempt == 2 {
				return nil, &arsenal.APIError{StatusCode: 429, Code: "rate_limited", RetryAfter: 45 * time.Second}
			}
			return &arsenal.KillmailSubmissionResponse{ID: "ok"}, nil
		},
	}
	s := New(Options{
		ProcChecker: &fakeProc{running: true},
		Ghost:       gh,
		Arsenal:     ar,
		Scopes:      fakeScopes{"map:read": true, "killboard:write": true, "industry:write": true},
		Now:         func() time.Time { return now },
		OnCollectionError: func(_, code, _ string, _ map[string]any) {
			reported = append(reported, code)
		},
	})
	s.SetAuthenticated(true, "Reaper One")

	// Pass 1: km-1 succeeds with attribution; km-2 hits 429 and stops immediately (km-3 and "losses" not tried).
	// Mining sync still proceeds unaffected and circuit breaker stays closed.
	st := s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 2 {
		t.Fatalf("expected exactly 2 upload attempts before stopping on 429, got %d", len(ar.kmSubs))
	}
	attr := ar.kmSubs[0].Attribution
	if attr == nil || attr.Source != "ghost_protocol" || attr.VictimCharacterID != "2001" || len(attr.Attackers) != 1 || attr.Attackers[0].CharacterID != "1001" {
		t.Fatalf("unexpected forwarded attribution: %+v", attr)
	}
	if st.KillmailsSynced != 1 || st.MiningSynced != 1 || st.CircuitOpen || st.ConsecutiveFailures != 0 {
		t.Fatalf("unexpected status after 429: %+v", st)
	}
	if len(reported) != 0 {
		t.Fatalf("expected 429 rate limits not to emit telemetry errors, got %v", reported)
	}

	// Pass 2 (within Retry-After window): no new HTTP attempts and no telemetry errors.
	now = now.Add(20 * time.Second)
	s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 2 || len(reported) != 0 {
		t.Fatalf("expected backoff to suppress uploads, calls=%d reported=%v", len(ar.kmSubs), reported)
	}

	// Pass 3 (after Retry-After expires): km-2 and km-3 succeed, km-1 is not resubmitted.
	now = now.Add(26 * time.Second)
	st = s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 4 {
		t.Fatalf("expected km-2 and km-3 to upload once after backoff (4 total), got %d", len(ar.kmSubs))
	}
	if st.KillmailsSynced != 3 {
		t.Fatalf("expected 3 total killmails synced after recovery, got %d", st.KillmailsSynced)
	}
}

func TestSyncerKillmailExponentialBackoffWithoutRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		kills: map[string]any{
			"reports": []any{
				map[string]any{
					"kill_id":  "km-exp",
					"raw_text": "2026.12.28 23:37:25\nVictim: A\nDestroyed: B\nSystem: SYS|001\nDamage Taken: 1\nInvolved parties:\nName: C (laid the final blow)\nDamage Done: 1\nDestroyed items:\n(none)\nDropped items:\n(none)",
				},
			},
		},
	}
	fail429 := true
	ar := &fakeArsenal{
		kmSubmitFn: func(arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error) {
			if fail429 {
				return nil, &arsenal.APIError{StatusCode: 429, Code: "rate_limited"}
			}
			return &arsenal.KillmailSubmissionResponse{ID: "ok"}, nil
		},
	}
	s := newKillSyncer(gh, ar, fakeScopes{"killboard:write": true})
	s.now = func() time.Time { return now }

	s.SyncOnce(t.Context()) // hit #1 -> 15s backoff
	if len(ar.kmSubs) != 1 {
		t.Fatalf("expected 1 attempt on first 429, got %d", len(ar.kmSubs))
	}
	now = now.Add(14 * time.Second)
	s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 1 {
		t.Fatalf("expected backoff active at 14s, got %d attempts", len(ar.kmSubs))
	}
	now = now.Add(2 * time.Second)
	s.SyncOnce(t.Context()) // hit #2 -> 30s backoff
	if len(ar.kmSubs) != 2 {
		t.Fatalf("expected second attempt at 16s, got %d", len(ar.kmSubs))
	}
	now = now.Add(20 * time.Second)
	s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 2 {
		t.Fatalf("expected doubled 30s backoff active at +20s, got %d attempts", len(ar.kmSubs))
	}
	fail429 = false
	now = now.Add(11 * time.Second)
	st := s.SyncOnce(t.Context())
	if len(ar.kmSubs) != 3 || st.KillmailsSynced != 1 {
		t.Fatalf("expected recovery after doubled backoff, calls=%d synced=%d", len(ar.kmSubs), st.KillmailsSynced)
	}
}

func TestSyncerInvalidAttributionFallbackMarksSubmittedOnce(t *testing.T) {
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		kills: map[string]any{
			"kills": []any{
				map[string]any{
					"kill_id":           "km-bad-attr",
					"kill_time":         float64(1798501045),
					"solar_system_name": "J51|221",
					"victim_id":         float64(2001),
					"victim_name":       "Herkules",
					"victim_ship":       "Reiver",
					"damage_taken":      float64(100),
					"attackers": []any{
						map[string]any{"character_id": float64(1001), "name": "Morgoth", "damage": float64(100), "final_blow": true},
					},
					"items": []any{},
				},
			},
		},
	}
	var reported []string
	srv := newInvalidAttributionFallbackServer(t)
	defer srv.Close()
	realClient := arsenal.NewClient(srv.URL, staticSyncToken("tok"), srv.Client())
	ar := &fakeArsenal{
		kmSubmitFn: func(sub arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error) {
			return realClient.SubmitKillmail(t.Context(), sub)
		},
	}
	s := New(Options{
		ProcChecker:       &fakeProc{running: true},
		Ghost:             gh,
		Arsenal:           ar,
		Scopes:            fakeScopes{"killboard:write": true},
		OnCollectionError: func(_, code, _ string, _ map[string]any) { reported = append(reported, code) },
	})
	s.SetAuthenticated(true, "Reaper One")

	st := s.SyncOnce(t.Context())
	if st.KillmailsSynced != 1 || len(reported) != 0 {
		t.Fatalf("expected fallback submit success with zero errors, synced=%d reported=%v", st.KillmailsSynced, reported)
	}
	// Second sync must NOT retry the already-submitted killmail.
	callsBefore := len(ar.kmSubs)
	st = s.SyncOnce(t.Context())
	if len(ar.kmSubs) != callsBefore || st.KillmailsSynced != 1 {
		t.Fatalf("expected killmail marked submitted after fallback, callsBefore=%d callsAfter=%d", callsBefore, len(ar.kmSubs))
	}
}

type staticSyncToken string

func (t staticSyncToken) AccessToken(context.Context) (string, error) { return string(t), nil }

func newInvalidAttributionFallbackServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload["attribution"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_killmail_attribution"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(arsenal.KillmailSubmissionResponse{ID: "hash-fb", Verification: "unverified", ArchiveStatus: "stored"})
	}))
}
