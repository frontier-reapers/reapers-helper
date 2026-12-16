package syncer

import (
	"context"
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
	listCalls int
	mapCalls  map[string]int
	infoCalls map[string]int
	clients   []ghost.GameClient
	known     *ghost.KnownSystemsResult
	smap      *ghost.SystemMapData
	smapByID  map[string]*ghost.SystemMapData
	info      *ghost.SystemMapInfo
	infoByID  map[string]*ghost.SystemMapInfo
	kills     map[string]any
}

func (g *fakeGhost) CLI() ghost.ResolvedCLI {
	return ghost.ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true, Server: "stillness"}
}

func (g *fakeGhost) ListClients(context.Context) ([]ghost.GameClient, error) {
	g.listCalls++
	return g.clients, nil
}

func (g *fakeGhost) ListKnownSystems(context.Context, string) (*ghost.KnownSystemsResult, error) {
	return g.known, nil
}

func (g *fakeGhost) GetSystemMap(_ context.Context, _ string, solarSystemID string) (*ghost.SystemMapData, error) {
	if g.mapCalls == nil {
		g.mapCalls = make(map[string]int)
	}
	g.mapCalls[solarSystemID]++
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
	if g.infoByID != nil {
		if v, ok := g.infoByID[solarSystemID]; ok {
			return v, nil
		}
	}
	return g.info, nil
}

func (g *fakeGhost) ListKillReports(context.Context, string, string) (map[string]any, error) {
	return g.kills, nil
}

type fakeArsenal struct {
	systems     []arsenal.GraphSystem
	conns       []arsenal.GraphConnection
	createdSys  int
	createdSurv int
	createdConn int
	createdKm   int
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
	return nil
}

func (a *fakeArsenal) CreateConnection(_ context.Context, _ arsenal.WorldFence, req arsenal.ConnectionCreateRequest, _ string) error {
	a.createdConn++
	a.conns = append(a.conns, arsenal.GraphConnection{SourceID: req.SourceID, TargetID: req.TargetID, Type: req.Type, Status: req.Status})
	return nil
}

func (a *fakeArsenal) SubmitKillmail(context.Context, string) (*arsenal.KillmailSubmissionResponse, error) {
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
	// GetMapInfo is skipped for the unvisited neighbor (30000002).
	st := s.SyncOnce(context.Background())
	if st.SystemsSynced != 3 || st.SurveysSynced != 3 {
		t.Fatalf("first sync = sys:%d surv:%d, want 3/3", st.SystemsSynced, st.SurveysSynced)
	}
	if gh.mapCalls["30000001"] != 1 || gh.infoCalls["30000001"] != 1 {
		t.Fatalf("expected 1 map/info call for Here, got map=%d info=%d", gh.mapCalls["30000001"], gh.infoCalls["30000001"])
	}
	if gh.mapCalls["30000002"] != 1 || gh.infoCalls["30000002"] != 0 {
		t.Fatalf("expected 1 map / 0 info calls for unvisited neighbor, got map=%d info=%d", gh.mapCalls["30000002"], gh.infoCalls["30000002"])
	}
	if gh.mapCalls["30000003"] != 1 || gh.infoCalls["30000003"] != 1 {
		t.Fatalf("expected 1 map/info call for visited neighbor, got map=%d info=%d", gh.mapCalls["30000003"], gh.infoCalls["30000003"])
	}

	// Second sync refreshes Here only, skipping already-surveyed neighbors.
	s.SyncOnce(context.Background())
	if gh.mapCalls["30000001"] != 2 || gh.mapCalls["30000002"] != 1 || gh.mapCalls["30000003"] != 1 {
		t.Fatalf("unexpected second sync mapCalls: %+v", gh.mapCalls)
	}
	if ar.createdSurv != 3 {
		t.Fatalf("createdSurv = %d, want 3 (deduped)", ar.createdSurv)
	}

	// When an unvisited neighbor becomes visited, it is re-queried (including GetMapInfo) and its richer survey is submitted.
	planets2 := 6
	gh.known.Systems[0].Visited = true
	gh.infoByID["30000002"] = &ghost.SystemMapInfo{SpectralClass: "M", PlanetCount: &planets2}
	st = s.SyncOnce(context.Background())
	if gh.mapCalls["30000002"] != 2 || gh.infoCalls["30000002"] != 1 {
		t.Fatalf("expected newly visited neighbor to be re-queried with GetMapInfo, got map=%d info=%d", gh.mapCalls["30000002"], gh.infoCalls["30000002"])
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
