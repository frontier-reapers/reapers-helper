// Package syncer coordinates low-frequency, client-gated background synchronization
// from GhostProtocol (read-only observe scope) to the Reapers Arsenal Member API.
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/killmail"
	"github.com/frontier-reapers/reapers-helper/internal/procwatch"
)

// GhostSource abstracts the GhostProtocol read-only operations needed by Syncer.
type GhostSource interface {
	CLI() ghost.ResolvedCLI
	ListClients(ctx context.Context) ([]ghost.GameClient, error)
	ListKnownSystems(ctx context.Context, character string) (*ghost.KnownSystemsResult, error)
	GetSystemMap(ctx context.Context, character, solarSystemID string) (*ghost.SystemMapData, error)
	GetMapInfo(ctx context.Context, character, solarSystemID string) (*ghost.SystemMapInfo, error)
	ListKillReports(ctx context.Context, character, kind string) (map[string]any, error)
}

// ArsenalTarget abstracts the Reapers Arsenal API operations needed by Syncer.
type ArsenalTarget interface {
	GetWorlds(ctx context.Context) (*arsenal.WorldCatalog, error)
	ListSystems(ctx context.Context, worldID string) ([]arsenal.GraphSystem, error)
	ListConnections(ctx context.Context, worldID string) ([]arsenal.GraphConnection, error)
	CreateSystems(ctx context.Context, fence arsenal.WorldFence, systems map[string]string, idempotencyKey string) error
	SubmitSystemSurvey(ctx context.Context, fence arsenal.WorldFence, systemID string, survey arsenal.SystemSurveyRequest, idempotencyKey string) error
	CreateConnection(ctx context.Context, fence arsenal.WorldFence, req arsenal.ConnectionCreateRequest, idempotencyKey string) error
	SubmitKillmail(ctx context.Context, rawText string) (*arsenal.KillmailSubmissionResponse, error)
}

// ScopeChecker reports whether the active OAuth session holds a given scope.
type ScopeChecker interface {
	HasScope(scope string) bool
}

// Status is the observable snapshot rendered in the Reapers Helper GUI.
type Status struct {
	ClientRunning      bool               `json:"clientRunning"`
	CLIPath            string             `json:"cliPath"`
	CLIExists          bool               `json:"cliExists"`
	CLIExplicit        bool               `json:"cliExplicit"`
	Server             string             `json:"server"`
	GameClients        []ghost.GameClient `json:"gameClients"`
	SelectedCharacter  string             `json:"selectedCharacter"`
	SelectedPaired     bool               `json:"selectedPaired"`
	CurrentSystemID    string             `json:"currentSystemId"`
	CurrentSystemName  string             `json:"currentSystemName"`
	CurrentSystemRecID string             `json:"currentSystemRecordId"`
	ActiveWorldID      string             `json:"activeWorldId"`
	ActiveWorldName    string             `json:"activeWorldName"`
	ActiveWorldVersion int64              `json:"activeWorldVersion"`
	Paused             bool               `json:"paused"`
	Syncing            bool               `json:"syncing"`
	LastSyncAt         string             `json:"lastSyncAt,omitempty"`
	LastSyncMessage    string             `json:"lastSyncMessage,omitempty"`
	LastError          string             `json:"lastError,omitempty"`
	SystemsSynced      int                `json:"systemsSynced"`
	SurveysSynced      int                `json:"surveysSynced"`
	ConnectionsSynced  int                `json:"connectionsSynced"`
	KillmailsSynced    int                `json:"killmailsSynced"`
	KillmailNote       string             `json:"killmailNote,omitempty"`
}

// Options configures a Syncer.
type Options struct {
	ProcChecker         procwatch.Checker
	Ghost               GhostSource
	Arsenal             ArsenalTarget
	Scopes              ScopeChecker
	ResolveClientCLI    func(clientExePath string) (ghost.ResolvedCLI, bool)
	PollInterval        time.Duration
	ClientCheckInterval time.Duration
	OnStatus            func(Status)
	Now                 func() time.Time
}

// Syncer runs low-frequency background sync only while EVE Frontier (exefile.exe) is open.
type Syncer struct {
	proc             procwatch.Checker
	ghost            GhostSource
	arsenal          ArsenalTarget
	scopes           ScopeChecker
	resolveClientCLI func(clientExePath string) (ghost.ResolvedCLI, bool)
	pollInterval     time.Duration
	checkInterval    time.Duration
	onStatus         func(Status)
	now              func() time.Time

	mu                sync.Mutex
	stepMu            sync.Mutex
	status            Status
	authenticated     bool
	preferredChar     string
	lastSyncAttempt   time.Time
	knownSystemsBySid map[string]string // solar_system_id -> Reapers Arsenal system record id
	knownSystemsByNm  map[string]string // system name -> Reapers Arsenal system record id
	knownConns        map[string]bool
	surveyedHashes    map[string]string
	surveyedNeighbors map[string]bool // recordID -> whether last neighbor survey had visited=true
	submittedKills    map[string]bool
	cachedWorldID     string
	triggerCh         chan struct{}
}

// New constructs a Syncer.
func New(opts Options) *Syncer {
	poll := opts.PollInterval
	if poll <= 0 {
		poll = 45 * time.Second
	}
	check := opts.ClientCheckInterval
	if check <= 0 {
		check = 15 * time.Second
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	cli := opts.Ghost.CLI()
	return &Syncer{
		proc:             opts.ProcChecker,
		ghost:            opts.Ghost,
		arsenal:          opts.Arsenal,
		scopes:           opts.Scopes,
		resolveClientCLI: opts.ResolveClientCLI,
		pollInterval:     poll,
		checkInterval:    check,
		onStatus:         opts.OnStatus,
		now:              nowFn,
		status: Status{
			CLIPath:     cli.Path,
			CLIExists:   cli.Exists,
			CLIExplicit: cli.Explicit,
			Server:      cli.Server,
		},
		knownSystemsBySid: make(map[string]string),
		knownSystemsByNm:  make(map[string]string),
		knownConns:        make(map[string]bool),
		surveyedHashes:    make(map[string]string),
		surveyedNeighbors: make(map[string]bool),
		submittedKills:    make(map[string]bool),
		triggerCh:         make(chan struct{}, 1),
	}
}

// Status returns a copy of the latest syncer status.
func (s *Syncer) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.status
	if len(s.status.GameClients) > 0 {
		cp.GameClients = append([]ghost.GameClient(nil), s.status.GameClients...)
	}
	return cp
}

// SetAuthenticated informs the syncer whether Reapers Arsenal OAuth is active.
func (s *Syncer) SetAuthenticated(auth bool, preferredCharacter string) {
	s.mu.Lock()
	s.authenticated = auth
	if preferredCharacter != "" {
		s.preferredChar = preferredCharacter
	}
	if !auth {
		s.cachedWorldID = ""
		s.status.ActiveWorldID = ""
		s.status.ActiveWorldName = ""
		s.status.ActiveWorldVersion = 0
		s.status.LastError = ""
	}
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	if auth {
		s.TriggerNow()
	}
}

// SelectCharacter pins a specific local GhostProtocol character for telemetry reads.
func (s *Syncer) SelectCharacter(name string) {
	s.mu.Lock()
	s.status.SelectedCharacter = strings.TrimSpace(name)
	s.status.SelectedPaired = false
	for _, gc := range s.status.GameClients {
		if gc.CharacterName == s.status.SelectedCharacter {
			s.status.SelectedPaired = gc.Paired
			break
		}
	}
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	s.TriggerNow()
}

// SetPaused pauses or resumes automatic background syncing.
func (s *Syncer) SetPaused(paused bool) {
	s.mu.Lock()
	s.status.Paused = paused
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	if !paused {
		s.TriggerNow()
	}
}

// RefreshCLI updates the displayed CLI status (e.g. after user selection or reset) and triggers a check.
func (s *Syncer) RefreshCLI(cli ghost.ResolvedCLI) {
	s.mu.Lock()
	s.applyCLIStatusLocked(cli)
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	s.TriggerNow()
}

func (s *Syncer) applyCLIStatusLocked(cli ghost.ResolvedCLI) {
	s.status.CLIPath = cli.Path
	s.status.CLIExists = cli.Exists
	s.status.CLIExplicit = cli.Explicit
	s.status.Server = cli.Server
	if cli.Exists && strings.Contains(s.status.LastError, "GhostProtocol CLI not found") {
		s.status.LastError = ""
	}
}

// TriggerNow schedules an immediate check/sync pass if the loop is running.
func (s *Syncer) TriggerNow() {
	select {
	case s.triggerCh <- struct{}{}:
	default:
	}
}

// Run executes the low-frequency background loop until ctx is cancelled.
func (s *Syncer) Run(ctx context.Context) {
	s.step(ctx, false)
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.triggerCh:
			s.step(ctx, true)
		case <-ticker.C:
			s.step(ctx, false)
		}
	}
}

// SyncOnce runs a single client-detection and sync pass synchronously (used by GUI "Sync Now" and tests).
func (s *Syncer) SyncOnce(ctx context.Context) Status {
	s.step(ctx, true)
	return s.Status()
}

func (s *Syncer) step(ctx context.Context, force bool) {
	if !s.stepMu.TryLock() {
		return
	}
	defer s.stepMu.Unlock()

	var running bool
	var clientExePath string
	if det, ok := s.proc.(procwatch.ClientDetector); ok {
		running, clientExePath = det.DetectClient()
	} else {
		running = s.proc.IsClientRunning()
	}

	if running && clientExePath != "" && s.resolveClientCLI != nil {
		if cli, changed := s.resolveClientCLI(clientExePath); changed {
			s.mu.Lock()
			s.applyCLIStatusLocked(cli)
			s.mu.Unlock()
		}
	}

	s.mu.Lock()
	s.status.ClientRunning = running
	if !running {
		s.status.GameClients = nil
		s.status.SelectedPaired = false
		s.status.Syncing = false
		s.status.LastSyncMessage = "Idle (EVE Frontier client not detected)"
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		return
	}
	s.mu.Unlock()

	clients, err := s.ghost.ListClients(ctx)
	s.mu.Lock()
	if err != nil {
		log.Printf("ERROR ghost.ListClients: %v", err)
		s.status.LastError = err.Error()
		s.status.GameClients = nil
		s.status.SelectedPaired = false
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		return
	}
	s.status.GameClients = clients
	s.reconcileSelectedLocked(clients)

	shouldSync := s.authenticated && !s.status.Paused && s.status.SelectedCharacter != "" && s.status.SelectedPaired
	if shouldSync && !force && !s.lastSyncAttempt.IsZero() && s.now().Sub(s.lastSyncAttempt) < s.pollInterval {
		shouldSync = false
	}
	if !shouldSync {
		if !s.authenticated {
			s.status.LastSyncMessage = "Waiting for Reapers Arsenal login"
		} else if s.status.SelectedCharacter == "" {
			s.status.LastSyncMessage = "In-game go to Settings → Ghost Protocol and check 'Allow external programs'"
		} else if !s.status.SelectedPaired {
			s.status.LastSyncMessage = "Client open — pair GhostProtocol (observe scope)"
		} else if s.status.Paused {
			s.status.LastSyncMessage = "Background sync paused"
		}
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		return
	}
	charName := s.status.SelectedCharacter
	s.status.Syncing = true
	s.status.LastError = ""
	s.status.LastSyncMessage = "Syncing with Reapers Arsenal…"
	s.lastSyncAttempt = s.now()
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)

	summary, syncErr := s.performSync(ctx, charName)

	s.mu.Lock()
	s.status.Syncing = false
	if syncErr != nil {
		log.Printf("ERROR sync (%s): %v", charName, syncErr)
		s.status.LastError = syncErr.Error()
	} else {
		s.status.LastError = ""
		s.status.LastSyncAt = s.now().UTC().Format(time.RFC3339)
		s.status.LastSyncMessage = summary
	}
	st = s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
}

func (s *Syncer) reconcileSelectedLocked(clients []ghost.GameClient) {
	if len(clients) == 0 {
		s.status.SelectedCharacter = ""
		s.status.SelectedPaired = false
		return
	}
	// Keep existing selection if still present.
	for _, gc := range clients {
		if gc.CharacterName == s.status.SelectedCharacter {
			s.status.SelectedPaired = gc.Paired
			return
		}
	}
	// Prefer a client matching the Reapers Arsenal OAuth character.
	if s.preferredChar != "" {
		for _, gc := range clients {
			if strings.EqualFold(gc.CharacterName, s.preferredChar) {
				s.status.SelectedCharacter = gc.CharacterName
				s.status.SelectedPaired = gc.Paired
				return
			}
		}
	}
	// Otherwise prefer the first paired client, then the first client.
	for _, gc := range clients {
		if gc.Paired {
			s.status.SelectedCharacter = gc.CharacterName
			s.status.SelectedPaired = true
			return
		}
	}
	s.status.SelectedCharacter = clients[0].CharacterName
	s.status.SelectedPaired = clients[0].Paired
}

func (s *Syncer) performSync(ctx context.Context, charName string) (string, error) {
	var parts []string

	if s.scopes.HasScope("map:read") {
		mapSummary, err := s.syncMapData(ctx, charName)
		if err != nil {
			return "", err
		}
		if mapSummary != "" {
			parts = append(parts, mapSummary)
		}
	}

	if s.scopes.HasScope("killboard:write") {
		kmSummary := s.syncKillmails(ctx, charName)
		if kmSummary != "" {
			parts = append(parts, kmSummary)
		}
	}

	if len(parts) == 0 {
		return "Up to date", nil
	}
	return strings.Join(parts, " • "), nil
}

func (s *Syncer) syncMapData(ctx context.Context, charName string) (string, error) {
	worlds, err := s.arsenal.GetWorlds(ctx)
	if err != nil {
		return "", err
	}
	if worlds.ActiveWorldID == "" {
		return "", errors.New("reapers-arsenal has no active world configured")
	}
	fence := arsenal.WorldFence{WorldID: worlds.ActiveWorldID, Version: worlds.Version}

	if err := s.ensureWorldCache(ctx, worlds.ActiveWorldID); err != nil {
		return "", err
	}

	s.mu.Lock()
	s.status.ActiveWorldID = worlds.ActiveWorldID
	s.status.ActiveWorldName = worlds.ActiveWorldName()
	s.status.ActiveWorldVersion = worlds.Version
	s.mu.Unlock()

	known, err := s.ghost.ListKnownSystems(ctx, charName)
	if err != nil {
		return "", err
	}

	allEntries := make([]ghost.KnownSystem, 0, 1+len(known.Systems))
	if known.Here.ID != "" && known.Here.Name != "" {
		allEntries = append(allEntries, known.Here)
	}
	allEntries = append(allEntries, known.Systems...)

	canWriteMap := s.scopes.HasScope("map:write")

	// 1. Submit any unseen systems in a single batch (up to 100).
	missingSystems := make(map[string]string)
	s.mu.Lock()
	for _, entry := range allEntries {
		if _, exists := s.knownSystemsBySid[entry.ID]; !exists && len(missingSystems) < 100 {
			missingSystems[entry.Name] = entry.ID
		}
	}
	s.mu.Unlock()

	newSystems := 0
	if canWriteMap && len(missingSystems) > 0 {
		idem := deterministicKey("sys", worlds.ActiveWorldID, sortedMapKeys(missingSystems))
		if err := s.arsenal.CreateSystems(ctx, fence, missingSystems, idem); err != nil {
			return "", err
		}
		newSystems = len(missingSystems)
		s.mu.Lock()
		s.status.SystemsSynced += newSystems
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		// Reload graph cache so we have record IDs for newly created systems.
		if err := s.reloadWorldCache(ctx, worlds.ActiveWorldID); err != nil {
			return "", err
		}
	}

	// Record current system info for GUI & SITREP pre-fill.
	s.mu.Lock()
	s.status.CurrentSystemID = known.Here.ID
	s.status.CurrentSystemName = known.Here.Name
	s.status.CurrentSystemRecID = s.knownSystemsBySid[known.Here.ID]
	s.mu.Unlock()

	// 2. Extract and submit 1-hop / via stargate connections immediately (fast; no extra GhostProtocol calls).
	newConns := 0
	if canWriteMap && known.Here.Name != "" {
		pairs := extractGatePairs(known)
		for _, pair := range pairs {
			if ctx.Err() != nil {
				break
			}
			srcID := s.lookupSystemByName(pair[0])
			dstID := s.lookupSystemByName(pair[1])
			if srcID == "" || dstID == "" || srcID == dstID {
				continue
			}
			edgeKey := canonicalEdgeKey(srcID, dstID)
			s.mu.Lock()
			seen := s.knownConns[edgeKey]
			s.mu.Unlock()
			if seen {
				continue
			}
			idem := deterministicKey("conn", worlds.ActiveWorldID, []string{edgeKey})
			err := s.arsenal.CreateConnection(ctx, fence, arsenal.ConnectionCreateRequest{
				SourceID:  srcID,
				TargetID:  dstID,
				Type:      "npc_gate",
				Direction: "bidirectional",
				Status:    "unverified",
			}, idem)
			if err != nil {
				log.Printf("WARN create connection (%s <-> %s): %v", pair[0], pair[1], err)
				if arsenal.IsWorldChanged(err) {
					return "", err
				}
				continue
			}
			s.mu.Lock()
			s.knownConns[edgeKey] = true
			s.status.ConnectionsSynced++
			st := s.copyStatusLocked()
			s.mu.Unlock()
			s.emit(st)
			newConns++
		}
	}

	// 3. Submit survey metadata for current system and surrounding known systems.
	newSurveys := 0
	if canWriteMap {
		type surveyTarget struct {
			entry  ghost.KnownSystem
			recID  string
			isHere bool
		}
		var targets []surveyTarget
		for _, entry := range allEntries {
			if entry.ID == "" {
				continue
			}
			recID := s.lookupSystemRecordID(entry.ID)
			if recID == "" {
				continue
			}
			isHere := entry.ID == known.Here.ID
			if !isHere {
				s.mu.Lock()
				prevVisited, alreadySurveyed := s.surveyedNeighbors[recID]
				s.mu.Unlock()
				if alreadySurveyed && (!entry.Visited || prevVisited) {
					continue
				}
			}
			targets = append(targets, surveyTarget{entry: entry, recID: recID, isHere: isHere})
		}

		for i, target := range targets {
			if ctx.Err() != nil {
				break
			}
			if len(targets) > 1 {
				s.mu.Lock()
				s.status.LastSyncMessage = fmt.Sprintf("Surveying %s (%d/%d)…", target.entry.Name, i+1, len(targets))
				st := s.copyStatusLocked()
				s.mu.Unlock()
				s.emit(st)
			}
			fetchMapInfo := target.isHere || target.entry.Visited
			ok, err := s.syncSystemSurvey(ctx, fence, charName, target.entry, target.recID, fetchMapInfo)
			if err != nil {
				log.Printf("ERROR survey (%s / %s): %v", target.entry.Name, target.recID, err)
				if arsenal.IsWorldChanged(err) {
					return "", err
				}
				continue
			}
			if !target.isHere {
				s.mu.Lock()
				s.surveyedNeighbors[target.recID] = target.entry.Visited
				s.mu.Unlock()
			}
			if ok {
				newSurveys++
				s.mu.Lock()
				s.status.SurveysSynced++
				st := s.copyStatusLocked()
				s.mu.Unlock()
				s.emit(st)
			}
		}
	}

	if newSystems == 0 && newSurveys == 0 && newConns == 0 {
		return fmt.Sprintf("Map up to date (%s)", known.Here.Name), nil
	}
	return fmt.Sprintf("Synced +%d systems, +%d surveys, +%d gates", newSystems, newSurveys, newConns), nil
}

func (s *Syncer) syncSystemSurvey(
	ctx context.Context,
	fence arsenal.WorldFence,
	charName string,
	entry ghost.KnownSystem,
	recordID string,
	fetchMapInfo bool,
) (bool, error) {
	smap, err := s.ghost.GetSystemMap(ctx, charName, entry.ID)
	if err != nil {
		log.Printf("WARN ghost.GetSystemMap (%s): %v", entry.ID, err)
	}
	var info *ghost.SystemMapInfo
	if fetchMapInfo {
		info, err = s.ghost.GetMapInfo(ctx, charName, entry.ID)
		if err != nil {
			log.Printf("WARN ghost.GetMapInfo (%s): %v", entry.ID, err)
		}
	}

	req := arsenal.SystemSurveyRequest{}
	hasField := false
	if entry.Region != "" {
		r := entry.Region
		req.RegionName = &r
		hasField = true
	}
	if smap != nil {
		if smap.CrudeUmbra != nil {
			req.CrudeUmbra = smap.CrudeUmbra
			hasField = true
		}
		if smap.InfestationIndex != nil {
			req.InfestationIndex = smap.InfestationIndex
			hasField = true
		}
	}
	if info != nil {
		if info.SpectralClass != "" {
			sc := info.SpectralClass
			req.SpectralClass = &sc
			hasField = true
		}
		if info.PlanetCount != nil {
			req.PlanetCount = info.PlanetCount
			hasField = true
		}
	}
	if !hasField {
		return false, nil
	}

	sigBytes, _ := json.Marshal(req)
	sig := string(sigBytes)
	s.mu.Lock()
	prev := s.surveyedHashes[recordID]
	s.mu.Unlock()
	if prev == sig {
		return false, nil
	}

	idem := deterministicKey("survey", fence.WorldID, []string{recordID, sig})
	if err := s.arsenal.SubmitSystemSurvey(ctx, fence, recordID, req, idem); err != nil {
		return false, err
	}
	s.mu.Lock()
	s.surveyedHashes[recordID] = sig
	s.mu.Unlock()
	return true, nil
}

func (s *Syncer) syncKillmails(ctx context.Context, charName string) string {
	submitted := 0
	skipped := 0
	var lastNote string

	for _, kind := range []string{"kills", "losses"} {
		resp, err := s.ghost.ListKillReports(ctx, charName, kind)
		if err != nil {
			lastNote = "Killmail sync deferred: " + err.Error()
			continue
		}
		candidates, sk := killmail.Extract(resp)
		skipped += sk
		for _, cand := range candidates {
			s.mu.Lock()
			already := s.submittedKills[cand.DedupeKey]
			s.mu.Unlock()
			if already {
				continue
			}
			_, err := s.arsenal.SubmitKillmail(ctx, cand.RawText)
			if err != nil && !arsenal.IsDuplicateKill(err) {
				lastNote = "Killmail upload error: " + err.Error()
				continue
			}
			s.mu.Lock()
			s.submittedKills[cand.DedupeKey] = true
			s.mu.Unlock()
			if err == nil {
				submitted++
			}
		}
	}

	s.mu.Lock()
	s.status.KillmailsSynced += submitted
	if lastNote != "" {
		s.status.KillmailNote = lastNote
	} else if skipped > 0 {
		s.status.KillmailNote = fmt.Sprintf("%d kill report(s) skipped (unmapped schema; deferred)", skipped)
	} else {
		s.status.KillmailNote = ""
	}
	s.mu.Unlock()

	if submitted > 0 {
		return fmt.Sprintf("+%d killmails", submitted)
	}
	return ""
}

func (s *Syncer) ensureWorldCache(ctx context.Context, worldID string) error {
	s.mu.Lock()
	cached := s.cachedWorldID == worldID && len(s.knownSystemsBySid) > 0
	s.mu.Unlock()
	if cached {
		return nil
	}
	return s.reloadWorldCache(ctx, worldID)
}

func (s *Syncer) reloadWorldCache(ctx context.Context, worldID string) error {
	systems, err := s.arsenal.ListSystems(ctx, worldID)
	if err != nil {
		return err
	}
	conns, err := s.arsenal.ListConnections(ctx, worldID)
	if err != nil {
		return err
	}

	bySid := make(map[string]string, len(systems))
	byName := make(map[string]string, len(systems))
	for _, sys := range systems {
		if sys.SolarSystemID != "" {
			bySid[sys.SolarSystemID] = sys.ID
		}
		if sys.Name != "" {
			byName[sys.Name] = sys.ID
		}
	}
	edges := make(map[string]bool, len(conns))
	for _, c := range conns {
		edges[canonicalEdgeKey(c.SourceID, c.TargetID)] = true
	}

	s.mu.Lock()
	s.cachedWorldID = worldID
	s.knownSystemsBySid = bySid
	s.knownSystemsByNm = byName
	s.knownConns = edges
	s.mu.Unlock()
	return nil
}

func (s *Syncer) lookupSystemRecordID(solarSystemID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.knownSystemsBySid[solarSystemID]
}

func (s *Syncer) lookupSystemByName(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.knownSystemsByNm[name]
}

func (s *Syncer) copyStatusLocked() Status {
	cp := s.status
	if len(s.status.GameClients) > 0 {
		cp.GameClients = append([]ghost.GameClient(nil), s.status.GameClients...)
	}
	return cp
}

func (s *Syncer) emit(st Status) {
	if s.onStatus != nil {
		s.onStatus(st)
	}
}

func extractGatePairs(known *ghost.KnownSystemsResult) [][2]string {
	seen := make(map[string]bool)
	var out [][2]string
	add := func(a, b string) {
		if a == "" || b == "" || a == b {
			return
		}
		k := canonicalEdgeKey(a, b)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, [2]string{a, b})
	}
	for _, sys := range known.Systems {
		if sys.StargateJumps == nil {
			continue
		}
		if *sys.StargateJumps == 1 {
			add(known.Here.Name, sys.Name)
		} else if *sys.StargateJumps > 1 && len(sys.Via) > 0 {
			chain := append([]string{known.Here.Name}, sys.Via...)
			chain = append(chain, sys.Name)
			for i := 0; i+1 < len(chain); i++ {
				add(chain[i], chain[i+1])
			}
		}
	}
	return out
}

func canonicalEdgeKey(a, b string) string {
	if a < b {
		return a + "<->" + b
	}
	return b + "<->" + a
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func deterministicKey(prefix, worldID string, parts []string) string {
	h := sha256.New()
	h.Write([]byte(prefix))
	h.Write([]byte("|"))
	h.Write([]byte(worldID))
	for _, p := range parts {
		h.Write([]byte("|"))
		h.Write([]byte(p))
	}
	return prefix + "-" + hex.EncodeToString(h.Sum(nil)[:12])
}
