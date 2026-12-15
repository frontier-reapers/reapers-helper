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
	clients   []ghost.GameClient
	known     *ghost.KnownSystemsResult
	smap      *ghost.SystemMapData
	info      *ghost.SystemMapInfo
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

func (g *fakeGhost) GetSystemMap(context.Context, string, string) (*ghost.SystemMapData, error) {
	return g.smap, nil
}

func (g *fakeGhost) GetMapInfo(context.Context, string, string) (*ghost.SystemMapInfo, error) {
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
	a.conns = append(a.conns, arsenal.GraphConnection{SourceID: req.SourceID, TargetID: req.TargetID})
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

	// Open client and sync once: creates 2 systems, 1 survey, 1 gate, 1 killmail.
	proc.running = true
	st = s.SyncOnce(context.Background())
	if !st.ClientRunning || st.SystemsSynced != 2 || st.SurveysSynced != 1 || st.ConnectionsSynced != 1 || st.KillmailsSynced != 1 {
		t.Fatalf("unexpected first sync status: %+v", st)
	}
	if st.ActiveWorldID != "550e8400-e29b-41d4-a716-446655440000" || st.ActiveWorldName != "stillness:e2c8" {
		t.Fatalf("unexpected active world in status: id=%q name=%q", st.ActiveWorldID, st.ActiveWorldName)
	}

	// Second immediate sync deduplicates cleanly (no redundant writes).
	st = s.SyncOnce(context.Background())
	if ar.createdSys != 2 || ar.createdSurv != 1 || ar.createdConn != 1 || ar.createdKm != 1 {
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
