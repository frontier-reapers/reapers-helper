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

	"github.com/frontier-reapers/go-ghostprotocol/procwatch"
	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/industry"
	"github.com/frontier-reapers/reapers-helper/internal/killmail"
	"github.com/frontier-reapers/reapers-helper/internal/mininglog"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

// Default failure-handling parameters for GhostProtocol / sync backoff and circuit breaking.
const (
	DefaultMaxConsecutiveFailures   = 5
	DefaultBackoffInitial           = 5 * time.Second
	DefaultBackoffMax               = 60 * time.Second
	defaultKillmailRateBackoffInit = 15 * time.Second
	defaultKillmailRateBackoffMax  = 5 * time.Minute
)

type stepMode int

const (
	stepScheduled stepMode = iota
	stepTriggered
	stepManual
)

// GhostSource abstracts the GhostProtocol read-only operations needed by Syncer.
type GhostSource interface {
	CLI() ghost.ResolvedCLI
	ListClients(ctx context.Context) ([]ghost.GameClient, error)
	ListKnownSystems(ctx context.Context, character string) (*ghost.KnownSystemsResult, error)
	GetSystemMap(ctx context.Context, character, solarSystemID string) (*ghost.SystemMapData, error)
	GetMapInfo(ctx context.Context, character, solarSystemID string) (*ghost.SystemMapInfo, error)
	ListKillReports(ctx context.Context, character, kind string) (map[string]any, error)
	Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error)
}

// ArsenalTarget abstracts the Reapers Arsenal API operations needed by Syncer.
type ArsenalTarget interface {
	GetWorlds(ctx context.Context) (*arsenal.WorldCatalog, error)
	ListSystems(ctx context.Context, worldID string) ([]arsenal.GraphSystem, error)
	ListConnections(ctx context.Context, worldID string) ([]arsenal.GraphConnection, error)
	CreateSystems(ctx context.Context, fence arsenal.WorldFence, systems map[string]string, idempotencyKey string) error
	SubmitSystemSurvey(ctx context.Context, fence arsenal.WorldFence, systemID string, survey arsenal.SystemSurveyRequest, idempotencyKey string) error
	CreateConnection(ctx context.Context, fence arsenal.WorldFence, req arsenal.ConnectionCreateRequest, idempotencyKey string) error
	SubmitKillmail(ctx context.Context, sub arsenal.KillmailSubmission) (*arsenal.KillmailSubmissionResponse, error)
	SubmitMiningLog(ctx context.Context, sub arsenal.MiningLogSubmission) (*arsenal.MiningLogReceipt, error)
	SubmitIndustryCatalog(ctx context.Context, kind string, records []json.RawMessage) error
}

// ScopeChecker reports whether the active OAuth session holds a given scope.
type ScopeChecker interface {
	HasScope(scope string) bool
}

// Status is the observable snapshot rendered in the Reapers Helper GUI.
type Status struct {
	ClientRunning       bool                `json:"clientRunning"`
	ClientSameLocation  bool                `json:"clientSameLocationCli"`
	CLIPath             string              `json:"cliPath"`
	CLIExists           bool                `json:"cliExists"`
	CLIExplicit         bool                `json:"cliExplicit"`
	Server              string              `json:"server"`
	GameClients         []ghost.GameClient  `json:"gameClients"`
	SelectedCharacter   string              `json:"selectedCharacter"`
	SelectedPaired      bool                `json:"selectedPaired"`
	CurrentSystemID     string              `json:"currentSystemId"`
	CurrentSystemName   string              `json:"currentSystemName"`
	CurrentSystemRecID  string              `json:"currentSystemRecordId"`
	ActiveWorldID       string              `json:"activeWorldId"`
	ActiveWorldName     string              `json:"activeWorldName"`
	ActiveWorldVersion  int64               `json:"activeWorldVersion"`
	Paused              bool                `json:"paused"`
	Syncing             bool                `json:"syncing"`
	LastSyncAt          string              `json:"lastSyncAt,omitempty"`
	LastSyncMessage     string              `json:"lastSyncMessage,omitempty"`
	LastError           string              `json:"lastError,omitempty"`
	SystemsSynced       int                 `json:"systemsSynced"`
	SurveysSynced       int                 `json:"surveysSynced"`
	ConnectionsSynced   int                 `json:"connectionsSynced"`
	KillmailsSynced     int                 `json:"killmailsSynced"`
	KillmailNote        string              `json:"killmailNote,omitempty"`
	UnmappedKills       []killmail.Unmapped `json:"unmappedKills,omitempty"`
	MiningSynced        int                 `json:"miningSynced"`
	MiningNote          string              `json:"miningNote,omitempty"`
	ConsecutiveFailures int                 `json:"consecutiveFailures"`
	MaxFailures         int                 `json:"maxFailures"`
	NextRetryAt         string              `json:"nextRetryAt,omitempty"`
	BackoffSeconds      int                 `json:"backoffSeconds,omitempty"`
	CircuitOpen         bool                `json:"circuitOpen"`
	CircuitError        string              `json:"circuitError,omitempty"`
}

// Options configures a Syncer.
type Options struct {
	ProcChecker            procwatch.Checker
	Ghost                  GhostSource
	Arsenal                ArsenalTarget
	Scopes                 ScopeChecker
	ResolveClientCLI       func(clientExePath string) (ghost.ResolvedCLI, bool)
	PollInterval           time.Duration
	ClientCheckInterval    time.Duration
	MaxConsecutiveFailures int
	BackoffInitial         time.Duration
	BackoffMax             time.Duration
	OnStatus               func(Status)
	OnCollectionError      func(category, errorCode, summary string, detail map[string]any)
	Now                    func() time.Time
	SurveyTimeoutThreshold time.Duration
	AfterFunc              func(d time.Duration, f func()) Timer
}

// Syncer runs low-frequency background sync only while EVE Frontier (exefile.exe) is open.
type Syncer struct {
	proc                   procwatch.Checker
	ghost                  GhostSource
	arsenal                ArsenalTarget
	scopes                 ScopeChecker
	resolveClientCLI       func(clientExePath string) (ghost.ResolvedCLI, bool)
	pollInterval           time.Duration
	checkInterval          time.Duration
	maxFailures            int
	backoffInitial         time.Duration
	backoffMax             time.Duration
	onStatus               func(Status)
	onError                func(category, errorCode, summary string, detail map[string]any)
	now                    func() time.Time
	surveyTimeoutThreshold time.Duration
	afterFunc              func(d time.Duration, f func()) Timer

	mu                sync.Mutex
	stepMu            sync.Mutex
	status            Status
	authenticated     bool
	preferredChar     string
	lastSyncAttempt   time.Time
	nextRetryAt       time.Time
	surveyTimeout     *telemetry.PipeTimeoutGate
	killmailTimeout   *telemetry.PipeTimeoutGate
	miningTimeout     *telemetry.PipeTimeoutGate
	industryCatalog   industry.Reporter
	knownSystemsBySid map[string]string // solar_system_id -> Reapers Arsenal system record id
	knownSystemsByNm  map[string]string // system name -> Reapers Arsenal system record id
	knownConns        map[string]bool
	surveyedHashes    map[string]string
	surveyedNeighbors map[string]bool // recordID -> whether last neighbor survey had visited=true
	submittedKills  map[string]bool
	loggedUnmapped  map[string]bool // killmail.Unmapped.Signature -> already written to the log file
	killmailBreaker *telemetry.Breaker
	miningSince     int64 // newest mining message time already submitted (unix seconds)
	cachedWorldID     string
	triggerCh         chan struct{}
	retryCh           chan struct{}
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
	maxFailures := opts.MaxConsecutiveFailures
	if maxFailures <= 0 {
		maxFailures = DefaultMaxConsecutiveFailures
	}
	backoffInitial := opts.BackoffInitial
	if backoffInitial <= 0 {
		backoffInitial = DefaultBackoffInitial
	}
	backoffMax := opts.BackoffMax
	if backoffMax <= 0 {
		backoffMax = DefaultBackoffMax
	}
	if backoffMax < backoffInitial {
		backoffMax = backoffInitial
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	surveyTimeoutThreshold := opts.SurveyTimeoutThreshold
	if surveyTimeoutThreshold <= 0 {
		surveyTimeoutThreshold = DefaultSurveyTimeoutThreshold
	}
	afterFn := opts.AfterFunc
	if afterFn == nil {
		afterFn = func(d time.Duration, f func()) Timer {
			return time.AfterFunc(d, f)
		}
	}
	cli := opts.Ghost.CLI()
	s := &Syncer{
		proc:                   opts.ProcChecker,
		ghost:                  opts.Ghost,
		arsenal:                opts.Arsenal,
		scopes:                 opts.Scopes,
		resolveClientCLI:       opts.ResolveClientCLI,
		pollInterval:           poll,
		checkInterval:          check,
		maxFailures:            maxFailures,
		backoffInitial:         backoffInitial,
		backoffMax:             backoffMax,
		onStatus:               opts.OnStatus,
		onError:                opts.OnCollectionError,
		now:                    nowFn,
		surveyTimeoutThreshold: surveyTimeoutThreshold,
		afterFunc:              afterFn,
		status: Status{
			CLIPath:     cli.Path,
			CLIExists:   cli.Exists,
			CLIExplicit: cli.Explicit,
			Server:      cli.Server,
			MaxFailures: maxFailures,
		},
		knownSystemsBySid: make(map[string]string),
		knownSystemsByNm:  make(map[string]string),
		knownConns:        make(map[string]bool),
		surveyedHashes:    make(map[string]string),
		surveyedNeighbors: make(map[string]bool),
		submittedKills:    make(map[string]bool),
		loggedUnmapped:    make(map[string]bool),
		killmailBreaker:   telemetry.NewBreaker(DefaultMaxConsecutiveFailures, defaultKillmailRateBackoffInit, defaultKillmailRateBackoffMax),
		triggerCh:         make(chan struct{}, 1),
		retryCh:           make(chan struct{}, 1),
	}
	s.surveyTimeout = s.newPipeTimeoutGate("location", "survey_sync_failed", "survey")
	s.killmailTimeout = s.newPipeTimeoutGate("killmail", "list_kill_reports_failed", "killmail listing")
	s.miningTimeout = s.newPipeTimeoutGate("mining", "list_game_messages_failed", "mining listing")
	return s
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
		s.clearAllPipeTimeouts()
		s.killmailBreaker.Rearm()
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

// SetPollInterval changes the background sync cadence (applies from the next tick).
func (s *Syncer) SetPollInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	s.mu.Lock()
	s.pollInterval = d
	s.mu.Unlock()
}

// SetPaused pauses or resumes automatic background syncing.
func (s *Syncer) SetPaused(paused bool) {
	s.mu.Lock()
	s.status.Paused = paused
	if paused {
		s.clearAllPipeTimeouts()
	}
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
	prevPath := s.status.CLIPath
	s.applyCLIStatusLocked(cli)
	if cli.Exists && cli.Path != prevPath {
		s.resetBackoffLocked()
		s.status.LastError = ""
		s.lastSyncAttempt = time.Time{}
	}
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	s.signalRetryUpdate()
	s.TriggerNow()
}

// Rearm resets the circuit breaker and backoff state and immediately schedules a retry.
func (s *Syncer) Rearm() Status {
	s.mu.Lock()
	s.resetBackoffLocked()
	s.killmailBreaker.Rearm()
	s.status.LastError = ""
	s.lastSyncAttempt = time.Time{}
	s.status.LastSyncMessage = "Re-armed — checking GhostProtocol…"
	st := s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	s.signalRetryUpdate()
	s.TriggerNow()
	return st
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

func (s *Syncer) resetBackoffLocked() {
	s.status.CircuitOpen = false
	s.status.CircuitError = ""
	s.status.ConsecutiveFailures = 0
	s.status.NextRetryAt = ""
	s.status.BackoffSeconds = 0
	s.nextRetryAt = time.Time{}
}

func (s *Syncer) recordSuccessLocked() {
	s.resetBackoffLocked()
	s.status.LastError = ""
}

func (s *Syncer) computeBackoff(failures int) time.Duration {
	if failures <= 1 {
		return s.backoffInitial
	}
	d := s.backoffInitial
	for i := 1; i < failures; i++ {
		if d >= s.backoffMax/2 {
			return s.backoffMax
		}
		d *= 2
	}
	if d > s.backoffMax {
		return s.backoffMax
	}
	return d
}

func formatRetryDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	secs := int((d + time.Second - 1) / time.Second)
	return fmt.Sprintf("%ds", secs)
}

func (s *Syncer) recordFailureLocked(err error) {
	msg := err.Error()
	s.status.LastError = msg
	s.status.Syncing = false
	s.status.ConsecutiveFailures++
	if s.status.ConsecutiveFailures >= s.maxFailures {
		s.status.CircuitOpen = true
		s.status.CircuitError = msg
		s.status.NextRetryAt = ""
		s.status.BackoffSeconds = 0
		s.nextRetryAt = time.Time{}
		s.status.LastSyncMessage = fmt.Sprintf(
			"Circuit breaker open after %d consecutive failures — click Re-arm to retry",
			s.status.ConsecutiveFailures,
		)
		return
	}
	delay := s.computeBackoff(s.status.ConsecutiveFailures)
	retryAt := s.now().Add(delay)
	s.nextRetryAt = retryAt
	s.status.NextRetryAt = retryAt.UTC().Format(time.RFC3339)
	secs := int((delay + time.Second - 1) / time.Second)
	if secs < 1 && delay > 0 {
		secs = 1
	}
	s.status.BackoffSeconds = secs
	s.status.LastSyncMessage = fmt.Sprintf(
		"Retrying in %s (failure %d/%d)…",
		formatRetryDuration(delay),
		s.status.ConsecutiveFailures,
		s.maxFailures,
	)
}

func (s *Syncer) signalRetryUpdate() {
	select {
	case s.retryCh <- struct{}{}:
	default:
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
	defer s.clearAllPipeTimeouts()
	s.step(ctx, stepScheduled)
	ticker := time.NewTicker(s.checkInterval)
	defer ticker.Stop()

	var retryTimer *time.Timer
	var retryC <-chan time.Time
	armRetry := func() {
		if retryTimer != nil {
			if !retryTimer.Stop() {
				select {
				case <-retryTimer.C:
				default:
				}
			}
			retryTimer = nil
			retryC = nil
		}
		s.mu.Lock()
		circuitOpen := s.status.CircuitOpen
		next := s.nextRetryAt
		now := s.now()
		s.mu.Unlock()
		if circuitOpen || next.IsZero() {
			return
		}
		wait := next.Sub(now)
		if wait < 0 {
			wait = 0
		}
		retryTimer = time.NewTimer(wait)
		retryC = retryTimer.C
	}
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()

	armRetry()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.triggerCh:
			s.step(ctx, stepTriggered)
			armRetry()
		case <-retryC:
			retryTimer = nil
			retryC = nil
			s.step(ctx, stepScheduled)
			armRetry()
		case <-s.retryCh:
			armRetry()
		case <-ticker.C:
			s.step(ctx, stepScheduled)
			armRetry()
		}
	}
}

// SyncOnce runs a single client-detection and sync pass synchronously (used by GUI "Sync Now" and tests).
func (s *Syncer) SyncOnce(ctx context.Context) Status {
	s.step(ctx, stepManual)
	return s.Status()
}

func (s *Syncer) step(ctx context.Context, mode stepMode) {
	if !s.stepMu.TryLock() {
		return
	}
	defer s.stepMu.Unlock()

	s.mu.Lock()
	if s.status.CircuitOpen {
		s.mu.Unlock()
		return
	}
	if mode != stepManual && !s.nextRetryAt.IsZero() && s.now().Before(s.nextRetryAt) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	var running bool
	var clientExePath string
	if det, ok := s.proc.(procwatch.ClientDetector); ok {
		running, clientExePath = det.DetectClient()
	} else {
		running = s.proc.IsClientRunning()
	}

	sameLocation := false
	if running && clientExePath != "" {
		if s.resolveClientCLI != nil {
			if cli, changed := s.resolveClientCLI(clientExePath); changed {
				s.mu.Lock()
				s.applyCLIStatusLocked(cli)
				s.mu.Unlock()
			}
		}
		s.mu.Lock()
		activePath := s.status.CLIPath
		server := s.status.Server
		s.mu.Unlock()
		if sib, ok := ghost.ResolveCLIFromClientExe(clientExePath, server); ok && sib.Exists && sameNormalizedPath(sib.Path, activePath) {
			sameLocation = true
		}
	}

	s.mu.Lock()
	s.status.ClientRunning = running
	s.status.ClientSameLocation = sameLocation
	if !running {
		s.status.GameClients = nil
		s.status.SelectedPaired = false
		s.status.ClientSameLocation = false
		s.status.Syncing = false
		s.clearAllPipeTimeouts()
		if !s.status.CircuitOpen {
			s.resetBackoffLocked()
			s.status.LastSyncMessage = "Idle (EVE Frontier client not detected)"
		}
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		s.signalRetryUpdate()
		return
	}
	s.mu.Unlock()

	clients, err := s.ghost.ListClients(ctx)
	s.mu.Lock()
	if err != nil {
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		log.Printf("ERROR ghost.ListClients: %v", err)
		s.status.GameClients = nil
		s.status.SelectedPaired = false
		s.recordFailureLocked(err)
		st := s.copyStatusLocked()
		s.mu.Unlock()
		s.emit(st)
		s.signalRetryUpdate()
		return
	}
	s.status.GameClients = clients
	s.reconcileSelectedLocked(clients)

	eligibleToSync := s.authenticated && !s.status.Paused && s.status.SelectedCharacter != "" && s.status.SelectedPaired
	shouldSync := eligibleToSync
	if shouldSync && mode == stepScheduled && s.status.ConsecutiveFailures == 0 && !s.lastSyncAttempt.IsZero() && s.now().Sub(s.lastSyncAttempt) < s.pollInterval {
		shouldSync = false
	}
	if !eligibleToSync {
		s.clearAllPipeTimeouts()
		if s.status.ConsecutiveFailures > 0 {
			s.recordSuccessLocked()
		}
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
		s.signalRetryUpdate()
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
	if s.scopes.HasScope("industry:write") {
		if n := s.industryCatalog.Poll(ctx, s.now(), s.ghost, charName, s.arsenal.SubmitIndustryCatalog); n > 0 && syncErr == nil {
			catalogSummary := fmt.Sprintf("Industry catalog: %d accepted", n)
			if summary == "Up to date" {
				summary = catalogSummary
			} else {
				summary += " • " + catalogSummary
			}
		}
	}

	s.mu.Lock()
	s.status.Syncing = false
	if syncErr != nil {
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		log.Printf("ERROR sync (%s): %v", charName, syncErr)
		s.recordFailureLocked(syncErr)
	} else {
		s.recordSuccessLocked()
		s.status.LastSyncAt = s.now().UTC().Format(time.RFC3339)
		s.status.LastSyncMessage = summary
	}
	st = s.copyStatusLocked()
	s.mu.Unlock()
	s.emit(st)
	s.signalRetryUpdate()
	s.maybeStagePipeTimeouts()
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

	if s.scopes.HasScope("industry:write") {
		if summary := s.syncMining(ctx, charName); summary != "" {
			parts = append(parts, summary)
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
		ghostTargets := 0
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
				if !entry.Visited && entry.Region == "" {
					continue
				}
				s.mu.Lock()
				prevVisited, alreadySurveyed := s.surveyedNeighbors[recID]
				s.mu.Unlock()
				if alreadySurveyed && (!entry.Visited || prevVisited) {
					continue
				}
			}
			if isHere || entry.Visited {
				ghostTargets++
			}
			targets = append(targets, surveyTarget{entry: entry, recID: recID, isHere: isHere})
		}

		consecutiveSurveyErrs := 0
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
			fetchSystemDetail := target.isHere || target.entry.Visited
			res, err := s.syncSystemSurvey(ctx, fence, charName, target.entry, target.recID, fetchSystemDetail)
			if err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				log.Printf("ERROR survey (%s / %s): %v", target.entry.Name, target.recID, err)
				if res.isPipeTimeout {
					s.surveyTimeout.Record()
				} else {
					class := classifySurveyError(ctx, res.boundary, err)
					s.reportCollectionError("location", "survey_sync_failed", err.Error(), map[string]any{
						"boundary":      res.boundary,
						"failure_class": class,
					})
				}
				if arsenal.IsWorldChanged(err) {
					return "", err
				}
				consecutiveSurveyErrs++
				if consecutiveSurveyErrs >= 2 || len(targets) == 1 || (res.boundary == "ghostprotocol" && ghostTargets == 1) {
					return "", err
				}
				continue
			}
			if res.ghostSucceeded {
				s.surveyTimeout.Clear()
			}
			if fetchSystemDetail {
				consecutiveSurveyErrs = 0
			}
			if !target.isHere {
				s.mu.Lock()
				s.surveyedNeighbors[target.recID] = target.entry.Visited
				s.mu.Unlock()
			}
			if res.submitted {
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

type surveyOutcome struct {
	submitted      bool
	ghostSucceeded bool
	boundary       string
	isPipeTimeout  bool
}

func classifySurveyError(ctx context.Context, boundary string, err error) string {
	if boundary == "arsenal" {
		if errors.Is(err, context.DeadlineExceeded) {
			return "arsenal_deadline_exceeded"
		}
		return "arsenal_error"
	}
	class, _ := classifyGhostCommandError(ctx, err)
	return class
}

func (s *Syncer) syncSystemSurvey(
	ctx context.Context,
	fence arsenal.WorldFence,
	charName string,
	entry ghost.KnownSystem,
	recordID string,
	fetchSystemDetail bool,
) (surveyOutcome, error) {
	var smap *ghost.SystemMapData
	var info *ghost.SystemMapInfo
	ghostSucceeded := false
	if fetchSystemDetail {
		var mapErr, infoErr error
		smap, mapErr = s.ghost.GetSystemMap(ctx, charName, entry.ID)
		if mapErr != nil {
			if ghost.IsUnknownSystem(mapErr) {
				log.Printf("INFO ghost.GetSystemMap (%s) unknown_system: %v", entry.ID, mapErr)
			} else {
				log.Printf("WARN ghost.GetSystemMap (%s): %v", entry.ID, mapErr)
			}
		}
		info, infoErr = s.ghost.GetMapInfo(ctx, charName, entry.ID)
		if infoErr != nil {
			if ghost.IsUnknownSystem(infoErr) {
				log.Printf("INFO ghost.GetMapInfo (%s) unknown_system: %v", entry.ID, infoErr)
			} else {
				log.Printf("WARN ghost.GetMapInfo (%s): %v", entry.ID, infoErr)
			}
		}
		mapFatal := mapErr != nil && !ghost.IsUnknownSystem(mapErr)
		infoFatal := infoErr != nil && !ghost.IsUnknownSystem(infoErr)
		switch {
		case mapFatal && infoFatal:
			return surveyOutcome{
				boundary:      "ghostprotocol",
				isPipeTimeout: ghost.IsPipeTimeout(mapErr) && ghost.IsPipeTimeout(infoErr),
			}, fmt.Errorf("ghostprotocol survey %s: %w", entry.Name, mapErr)
		case mapFatal && infoErr != nil:
			return surveyOutcome{
				boundary:      "ghostprotocol",
				isPipeTimeout: ghost.IsPipeTimeout(mapErr),
			}, fmt.Errorf("ghostprotocol survey %s: %w", entry.Name, mapErr)
		case infoFatal && mapErr != nil:
			return surveyOutcome{
				boundary:      "ghostprotocol",
				isPipeTimeout: ghost.IsPipeTimeout(infoErr),
			}, fmt.Errorf("ghostprotocol survey %s: %w", entry.Name, infoErr)
		}
		ghostSucceeded = mapErr == nil || infoErr == nil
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
		return surveyOutcome{ghostSucceeded: ghostSucceeded}, nil
	}

	sigBytes, _ := json.Marshal(req)
	sig := string(sigBytes)
	s.mu.Lock()
	prev := s.surveyedHashes[recordID]
	s.mu.Unlock()
	if prev == sig {
		return surveyOutcome{ghostSucceeded: ghostSucceeded}, nil
	}

	idem := deterministicKey("survey", fence.WorldID, []string{recordID, sig})
	if err := s.arsenal.SubmitSystemSurvey(ctx, fence, recordID, req, idem); err != nil {
		return surveyOutcome{boundary: "arsenal"}, fmt.Errorf("survey %s (%s): %w", entry.Name, entry.ID, err)
	}
	s.mu.Lock()
	s.surveyedHashes[recordID] = sig
	s.mu.Unlock()
	return surveyOutcome{submitted: true, ghostSucceeded: ghostSucceeded}, nil
}

// classifyGhostCommandError distinguishes parent cancellation from structured
// GhostProtocol client-unavailable, pipe-timeout, per-call deadline, and
// unclassified command failures without guessing from human-readable text.
func classifyGhostCommandError(ctx context.Context, err error) (failureClass string, parentCancelled bool) {
	if ctx != nil && ctx.Err() != nil {
		return "parent_cancelled", true
	}
	switch {
	case ghost.IsClientUnavailable(err):
		return "client_unavailable", false
	case ghost.IsPipeTimeout(err):
		return "pipe_timeout", false
	case errors.Is(err, context.DeadlineExceeded):
		return "call_deadline_exceeded", false
	default:
		return "command_error", false
	}
}

func (s *Syncer) syncKillmails(ctx context.Context, charName string) string {
	submitted := 0
	var lastNote string
	var unmapped []killmail.Unmapped
	anyFailed := false
	pipeTimedOut := false

	for _, kind := range []string{"kills", "losses"} {
		if ctx.Err() != nil {
			return ""
		}
		resp, err := s.ghost.ListKillReports(ctx, charName, kind)
		if err != nil {
			class, parentCancelled := classifyGhostCommandError(ctx, err)
			if parentCancelled {
				return ""
			}
			anyFailed = true
			if class == "client_unavailable" {
				log.Printf("INFO killmail list_kill_reports (%s) unavailable: %v", kind, err)
				lastNote = "Killmail sync deferred: game client unavailable"
				continue
			}
			log.Printf("ERROR killmail list_kill_reports (%s, %s): %v", kind, class, err)
			if class == "pipe_timeout" {
				pipeTimedOut = true
				lastNote = "Killmail sync deferred: " + err.Error()
				continue
			}
			s.reportCollectionError("killmail", "list_kill_reports_failed", err.Error(), map[string]any{
				"kind":          kind,
				"failure_class": class,
			})
			lastNote = "Killmail sync deferred: " + err.Error()
			continue
		}
		res := killmail.ExtractDetailed(resp)
		for _, u := range res.Unmapped {
			u.Kind = kind
			unmapped = append(unmapped, u)
			s.logUnmappedOnce(u)
		}
		n, note, rateLimited := s.submitKillCandidates(ctx, res.Candidates)
		submitted += n
		if note != "" {
			lastNote = note
		}
		if rateLimited {
			break
		}
	}
	if pipeTimedOut {
		s.killmailTimeout.Record()
	} else {
		s.killmailTimeout.Clear()
	}

	s.mu.Lock()
	s.status.KillmailsSynced += submitted
	if !anyFailed || len(unmapped) > 0 {
		s.status.UnmappedKills = unmapped
	}
	switch {
	case lastNote != "":
		s.status.KillmailNote = lastNote
	case len(unmapped) > 0:
		s.status.KillmailNote = fmt.Sprintf("%d kill report(s) skipped (unmapped schema) — see details below", len(unmapped))
	default:
		s.status.KillmailNote = ""
	}
	s.mu.Unlock()

	if submitted > 0 {
		return fmt.Sprintf("+%d killmails", submitted)
	}
	return ""
}

// logUnmappedOnce writes each distinct unmapped report shape to the log file a single time per run.
func (s *Syncer) logUnmappedOnce(u killmail.Unmapped) {
	s.mu.Lock()
	seen := s.loggedUnmapped[u.Signature]
	s.loggedUnmapped[u.Signature] = true
	s.mu.Unlock()
	if seen {
		return
	}
	log.Printf("WARN killmail unmapped %s report (%s): %s; fields=%v; sample=%s",
		u.Kind, u.Signature, u.Reason, u.Fields, strings.ReplaceAll(u.Sample, "\n", " "))
	// Missing final-blow data is an expected source gap (e.g. environmental kills).
	// Keep it as a local diagnostic, not a collection-error upload.
	if u.Code == "missing_final_blow" || u.Code == "missing_final_blow_identity" {
		return
	}
	detail := map[string]any{
		"kind":      u.Kind,
		"signature": u.Signature,
		"fields":    u.Fields,
	}
	if u.Code != "" {
		detail["reason_code"] = u.Code
	}
	s.reportCollectionError("killmail", "unmapped_kill_report", u.Reason, detail)
}

func (s *Syncer) submitKillCandidates(ctx context.Context, candidates []killmail.Candidate) (int, string, bool) {
	submitted := 0
	var note string
	for _, cand := range candidates {
		now := s.now()
		s.mu.Lock()
		already := s.submittedKills[cand.DedupeKey]
		s.mu.Unlock()
		if already {
			continue
		}
		if wait := s.killmailBreaker.RetryRemaining(now); wait > 0 {
			return submitted, fmt.Sprintf("Killmail upload paused (rate limited) — retrying in %s", formatRetryDuration(wait)), true
		}
		sub := arsenal.KillmailSubmission{RawText: cand.RawText, Attribution: cand.Attribution}
		_, err := s.arsenal.SubmitKillmail(ctx, sub)
		if err != nil && arsenal.IsRateLimited(err) {
			hdrDelay, _ := arsenal.RetryAfterDuration(err)
			delay := s.killmailBreaker.DeferBackoff(err, hdrDelay, s.now())
			log.Printf("WARN killmail upload rate limited (%s); backing off %s", cand.DedupeKey, formatRetryDuration(delay))
			return submitted, fmt.Sprintf("Killmail upload paused (rate limited) — retrying in %s", formatRetryDuration(delay)), true
		}
		if err != nil && !arsenal.IsDuplicateKill(err) {
			log.Printf("ERROR killmail upload (%s): %v", cand.DedupeKey, err)
			s.reportCollectionError("killmail", "killmail_upload_failed", err.Error(), nil)
			note = "Killmail upload error: " + err.Error()
			continue
		}
		s.mu.Lock()
		s.submittedKills[cand.DedupeKey] = true
		s.mu.Unlock()
		s.killmailBreaker.RecordSuccess()
		if err == nil {
			submitted++
		}
	}
	return submitted, note, false
}

// syncMining pushes new `(mining)` lines from the in-game log window to Reapers Arsenal Industry.
func (s *Syncer) syncMining(ctx context.Context, charName string) string {
	if ctx.Err() != nil {
		return ""
	}
	resp, err := s.ghost.Call(ctx, charName, "list_game_messages", map[string]any{"limit": 200})
	if err != nil {
		class, parentCancelled := classifyGhostCommandError(ctx, err)
		if parentCancelled {
			return ""
		}
		if class == "client_unavailable" {
			s.miningTimeout.Clear()
			log.Printf("INFO mining list_game_messages failed (%s): %v", class, err)
			s.setMiningNote("Mining sync deferred: game client unavailable")
			return ""
		}
		log.Printf("ERROR mining list_game_messages failed (%s): %v", class, err)
		if class == "pipe_timeout" {
			s.miningTimeout.Record()
			s.setMiningNote("Mining sync deferred: " + err.Error())
			return ""
		}
		s.miningTimeout.Clear()
		s.reportCollectionError("mining", "list_game_messages_failed", err.Error(), map[string]any{
			"failure_class": class,
		})
		s.setMiningNote("Mining sync deferred: " + err.Error())
		return ""
	}
	s.miningTimeout.Clear()
	s.mu.Lock()
	since := s.miningSince
	system := s.status.CurrentSystemName
	s.mu.Unlock()

	messages := mininglog.Parse(resp)
	mining := mininglog.CountMining(messages)
	lines, newest := mininglog.Lines(messages, since)
	log.Printf("INFO mining list_game_messages succeeded: %d mining, %d other (%d eligible for upload)", mining, len(messages)-mining, len(lines))
	if len(lines) == 0 {
		s.setMiningNote("")
		return ""
	}
	inserted, note := s.submitMiningBatches(ctx, lines, system)
	s.mu.Lock()
	if note == "" && newest > s.miningSince {
		s.miningSince = newest
	}
	s.status.MiningSynced += inserted
	s.status.MiningNote = note
	s.mu.Unlock()
	if inserted > 0 {
		return fmt.Sprintf("+%d mining cycles", inserted)
	}
	return ""
}

func (s *Syncer) submitMiningBatches(ctx context.Context, lines []string, system string) (int, string) {
	inserted := 0
	for _, batch := range mininglog.Batches(lines, mininglog.MaxLinesPerBatch) {
		receipt, err := s.arsenal.SubmitMiningLog(ctx, arsenal.MiningLogSubmission{
			RawLog:          strings.Join(batch, "\n"),
			SolarSystemName: system,
			Source:          "helper",
		})
		if err != nil {
			log.Printf("ERROR mining upload (%d lines): %v", len(batch), err)
			s.reportCollectionError("mining", "mining_upload_failed", err.Error(), map[string]any{"lines": len(batch)})
			return inserted, "Mining upload error: " + err.Error()
		}
		inserted += receipt.Inserted
	}
	return inserted, ""
}

func (s *Syncer) setMiningNote(note string) {
	s.mu.Lock()
	s.status.MiningNote = note
	s.mu.Unlock()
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

func (s *Syncer) reportCollectionError(category, errorCode, summary string, detail map[string]any) {
	if s.onError != nil {
		s.onError(category, errorCode, summary, detail)
	}
}

func sameNormalizedPath(a, b string) bool {
	na := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(a), `\`, "/"))
	nb := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(b), `\`, "/"))
	return na != "" && na == nb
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
