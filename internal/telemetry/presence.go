package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

// Telemetry timing constants.
const (
	DefaultHeartbeatInterval = 5 * time.Minute
	DefaultSystemDebounce    = 15 * time.Second
	DefaultShipsRefresh      = 45 * time.Second
	ServerOfflineAfter       = 12 * time.Minute
	WarningInterval          = 7 * 24 * time.Hour
	ConsentVersion           = "telemetry-v1"
	accountRecheckInterval   = time.Minute
)

// ScopeChecker reports whether the active OAuth session holds a given scope.
type ScopeChecker interface {
	HasScope(scope string) bool
}

// PresenceTarget abstracts the Arsenal telemetry HTTP calls used by PresenceReporter.
type PresenceTarget interface {
	ReportPresence(ctx context.Context, req arsenal.PresenceReportRequest) (*arsenal.PresenceReportResponse, error)
	RecordTelemetryConsent(ctx context.Context, version string) error
}

// ShipsSource abstracts querying GhostProtocol `list_ships` (observe scope).
type ShipsSource interface {
	ListVisibleShips(ctx context.Context, character string) ([]ghost.VisibleShip, error)
}

// LocalSnapshot supplies the latest game-client & syncer state to PresenceReporter.
type LocalSnapshot struct {
	ClientRunning     bool
	SameLocationCLI   bool
	SelectedCharacter string
	SelectedPaired    bool
	CurrentSystemID   string
	CurrentSystemName string
	CharacterMismatch bool
}

// ProximityEntry is one same-system tribe member rendered in the Proximity panel.
type ProximityEntry struct {
	CharacterID     string  `json:"characterId"`
	GameID          string  `json:"gameId"`
	CharacterName   string  `json:"characterName"`
	SolarSystemID   string  `json:"solarSystemId"`
	SolarSystemName string  `json:"solarSystemName"`
	LastSeenAt      int64   `json:"lastSeenAt"`
	DistanceLY      int     `json:"distanceLy"`
	VisibleOnGrid   bool    `json:"visibleOnGrid"`
	DistanceM       float64 `json:"distanceM,omitempty"`
}

// Status is the observable telemetry snapshot exposed to the Wails UI.
type Status struct {
	State               string               `json:"state"` // online | offline | paused | ineligible | opt_in_required
	HasScopes           bool                 `json:"hasScopes"`
	Eligible            bool                 `json:"eligible"`
	Consented           bool                 `json:"consented"`
	Paused              bool                 `json:"paused"`
	PausedUntil         string               `json:"pausedUntil,omitempty"`
	ShowWarning         bool                 `json:"showWarning"`
	ShowUpgradeModal    bool                 `json:"showUpgradeModal"`
	LastHeartbeatAt     string               `json:"lastHeartbeatAt,omitempty"`
	LastError           string               `json:"lastError,omitempty"`
	Proximity           []ProximityEntry     `json:"proximity"`
	ConsecutiveFailures int                  `json:"consecutiveFailures"`
	CircuitOpen         bool                 `json:"circuitOpen"`
	CircuitError        string               `json:"circuitError,omitempty"`
	ErrorsReportedCount int                  `json:"errorsReportedCount"`
	PendingErrors       []PendingErrorReport `json:"pendingErrors,omitempty"`
	ErrorCircuitOpen    bool                 `json:"errorCircuitOpen"`
	ErrorCircuitError   string               `json:"errorCircuitError,omitempty"`
}

// PresenceOptions configures a PresenceReporter.
type PresenceOptions struct {
	Target               PresenceTarget
	Scopes               ScopeChecker
	Ships                ShipsSource
	Errors               *ErrorReporter
	Snapshot             func() LocalSnapshot
	HelperVersion        string
	HeartbeatInterval    time.Duration
	SystemDebounce       time.Duration
	ShipsRefresh         time.Duration
	WarningDismissedAt   string
	Paused               bool
	PausedUntil          string
	UpgradeDismissed     bool
	OnStatus             func(Status)
	Now                  func() time.Time
	PipeTimeoutThreshold time.Duration
	AfterFunc            func(d time.Duration, f func()) Timer
	// RevalidateAccount checks authorization and current consent without sending presence data.
	RevalidateAccount func(context.Context) bool
}

// PresenceReporter manages opt-in online/paused/offline reporting and same-system proximity
// behind its own isolated circuit breaker.
type PresenceReporter struct {
	target         PresenceTarget
	scopes         ScopeChecker
	ships          ShipsSource
	errors         *ErrorReporter
	snapshotFn     func() LocalSnapshot
	helperVersion  string
	heartbeatEvery time.Duration
	systemDebounce time.Duration
	shipsEvery     time.Duration
	onStatus       func(Status)
	now            func() time.Time
	breaker        *Breaker
	shipsTimeout   *PipeTimeoutGate
	revalidate     func(context.Context) bool

	mu                 sync.Mutex
	authenticated      bool
	eligible           bool
	consented          bool
	accessDenied       bool
	accessRetryAt      time.Time
	accountGeneration  uint64
	paused             bool
	pausedUntil        time.Time
	pauseAcked         bool
	warningDismissedAt time.Time
	upgradeDismissed   bool
	lastReportedState  string
	lastReportedSysID  string
	lastHeartbeat      time.Time
	lastError          string
	proximity          []ProximityEntry
	cachedShips        []ghost.VisibleShip
	cachedShipsChar    string
	lastShipsRead      time.Time
	triggerCh          chan struct{}
}

// NewPresenceReporter constructs a PresenceReporter.
func NewPresenceReporter(opts PresenceOptions) *PresenceReporter {
	hb := opts.HeartbeatInterval
	if hb <= 0 {
		hb = DefaultHeartbeatInterval
	}
	deb := opts.SystemDebounce
	if deb <= 0 {
		deb = DefaultSystemDebounce
	}
	sr := opts.ShipsRefresh
	if sr <= 0 {
		sr = DefaultShipsRefresh
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	var pausedUntil time.Time
	if opts.PausedUntil != "" {
		if parsed, err := time.Parse(time.RFC3339, opts.PausedUntil); err == nil {
			pausedUntil = parsed
		}
	}
	var warningAt time.Time
	if opts.WarningDismissedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, opts.WarningDismissedAt); err == nil {
			warningAt = parsed
		}
	}
	p := &PresenceReporter{
		target:             opts.Target,
		scopes:             opts.Scopes,
		ships:              opts.Ships,
		errors:             opts.Errors,
		snapshotFn:         opts.Snapshot,
		helperVersion:      strings.TrimSpace(opts.HelperVersion),
		heartbeatEvery:     hb,
		systemDebounce:     deb,
		shipsEvery:         sr,
		onStatus:           opts.OnStatus,
		now:                nowFn,
		breaker:            NewBreaker(DefaultMaxFailures, DefaultBackoffStart, DefaultBackoffMax),
		revalidate:         opts.RevalidateAccount,
		paused:             opts.Paused,
		pausedUntil:        pausedUntil,
		warningDismissedAt: warningAt,
		upgradeDismissed:   opts.UpgradeDismissed,
		triggerCh:          make(chan struct{}, 1),
	}
	p.shipsTimeout = NewPipeTimeoutGate(PipeTimeoutGateOptions{
		Threshold: opts.PipeTimeoutThreshold,
		Now:       nowFn,
		AfterFunc: opts.AfterFunc,
		StillExpected: func() bool {
			return p.shipsExpected()
		},
		OnStage: func(elapsed time.Duration, attempts int) {
			if p.errors == nil {
				return
			}
			breakerOpen := p.breaker.Snapshot().CircuitOpen
			summary := fmt.Sprintf(
				"GhostProtocol list_ships pipe_error (timeout) persisted for %s (%d failed attempts, presence breaker open=%t)",
				elapsed.Truncate(time.Second),
				attempts,
				breakerOpen,
			)
			p.errors.Report(ErrorReport{
				Category:  "location",
				ErrorCode: "list_ships_failed",
				Summary:   summary,
				Detail: map[string]any{
					"failure_class":         "pipe_error:timeout",
					"elapsed_seconds":       int(elapsed / time.Second),
					"failed_attempts":       attempts,
					"presence_breaker_open": breakerOpen,
				},
			})
		},
	})
	return p
}

// SetAccount updates authentication, eligibility, and server-recorded consent state.
func (p *PresenceReporter) SetAccount(auth, eligible, consented bool) {
	p.mu.Lock()
	wasDenied := p.accessDenied
	p.accountGeneration++
	p.accessRetryAt = time.Time{}
	p.authenticated = auth
	p.eligible = eligible
	p.consented = consented
	if !auth {
		p.accessDenied = false
		p.lastReportedState = ""
		p.lastReportedSysID = ""
		p.lastHeartbeat = time.Time{}
		p.pauseAcked = false
		p.proximity = nil
		p.cachedShips = nil
		p.cachedShipsChar = ""
		p.lastShipsRead = time.Time{}
		p.lastError = ""
		p.shipsTimeout.Clear()
	} else if wasDenied && eligible && consented {
		p.accessDenied = false
		p.lastError = ""
		p.breaker.RecordSuccess()
	}
	st := p.buildStatusLocked(p.now())
	p.mu.Unlock()
	p.emit(st)
	if auth && !p.isAccessDenied() {
		p.Trigger()
	}
}

func (p *PresenceReporter) isAccessDenied() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.accessDenied
}

// Trigger wakes the reporter loop to evaluate system changes immediately.
func (p *PresenceReporter) Trigger() {
	select {
	case p.triggerCh <- struct{}{}:
	default:
	}
}

// Pause pauses status reporting for d (0 = indefinite) and immediately notifies the server.
func (p *PresenceReporter) Pause(ctx context.Context, d time.Duration) (bool, string) {
	now := p.now()
	p.mu.Lock()
	p.paused = true
	p.pauseAcked = false
	if d > 0 {
		p.pausedUntil = now.Add(d).UTC()
	} else {
		p.pausedUntil = time.Time{}
	}
	p.proximity = nil
	p.shipsTimeout.Clear()
	pausedUntilStr := ""
	var pausedUntilMS *int64
	if !p.pausedUntil.IsZero() {
		pausedUntilStr = p.pausedUntil.Format(time.RFC3339)
		ms := p.pausedUntil.UnixMilli()
		pausedUntilMS = &ms
	}
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)

	p.sendTransition(ctx, arsenal.PresenceReportRequest{
		Status:        "paused",
		PausedUntil:   pausedUntilMS,
		HelperVersion: p.helperVersion,
	})
	return true, pausedUntilStr
}

// Resume clears pause state and immediately re-evaluates online reporting.
func (p *PresenceReporter) Resume(ctx context.Context) {
	p.mu.Lock()
	p.paused = false
	p.pauseAcked = false
	p.pausedUntil = time.Time{}
	p.lastHeartbeat = time.Time{}
	st := p.buildStatusLocked(p.now())
	p.mu.Unlock()
	p.emit(st)
	p.Step(ctx)
}

// DismissWarning records dismissal of the 7-day location warning banner.
func (p *PresenceReporter) DismissWarning() string {
	now := p.now().UTC()
	p.mu.Lock()
	p.warningDismissedAt = now
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)
	return now.Format(time.RFC3339)
}

// DismissUpgradeModal hides the scope-upgrade modal for the current user preference.
func (p *PresenceReporter) DismissUpgradeModal() {
	p.mu.Lock()
	p.upgradeDismissed = true
	st := p.buildStatusLocked(p.now())
	p.mu.Unlock()
	p.emit(st)
}

// ResetUpgradeDismissed clears the in-memory scope-upgrade modal dismissal flag.
func (p *PresenceReporter) ResetUpgradeDismissed() {
	p.mu.Lock()
	p.upgradeDismissed = false
	st := p.buildStatusLocked(p.now())
	p.mu.Unlock()
	p.emit(st)
}

// Rearm resets the presence reporter's isolated circuit breaker and triggers a check.
func (p *PresenceReporter) Rearm() Status {
	p.breaker.Rearm()
	p.mu.Lock()
	p.lastError = ""
	p.lastHeartbeat = time.Time{}
	st := p.buildStatusLocked(p.now())
	p.mu.Unlock()
	p.emit(st)
	p.Trigger()
	return st
}

// ReportOffline sends a best-effort offline status update (used on app shutdown).
func (p *PresenceReporter) ReportOffline(ctx context.Context) {
	p.mu.Lock()
	wasOnline := p.lastReportedState == "online"
	canSend := p.authenticated && p.eligible && p.consented && p.hasScopes()
	p.mu.Unlock()
	if !wasOnline || !canSend {
		return
	}
	p.sendTransition(ctx, arsenal.PresenceReportRequest{Status: "offline", HelperVersion: p.helperVersion})
}

// Status returns the current observable telemetry status.
func (p *PresenceReporter) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buildStatusLocked(p.now())
}

// Run executes the background presence loop until ctx is cancelled.
func (p *PresenceReporter) Run(ctx context.Context) {
	defer p.shipsTimeout.Clear()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	p.Step(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.triggerCh:
			p.Step(ctx)
		case <-ticker.C:
			p.Step(ctx)
		}
	}
}

// Step runs one presence evaluation pass.
func (p *PresenceReporter) Step(ctx context.Context) {
	now := p.now()
	if !p.breaker.Allow(now) {
		return
	}
	snap := LocalSnapshot{}
	if p.snapshotFn != nil {
		snap = p.snapshotFn()
	}

	p.mu.Lock()
	// Auto-resume when a timed pause expires.
	if p.paused && !p.pausedUntil.IsZero() && !now.Before(p.pausedUntil) {
		p.paused = false
		p.pauseAcked = false
		p.pausedUntil = time.Time{}
		p.lastHeartbeat = time.Time{}
	}
	auth := p.authenticated
	eligible := p.eligible
	consented := p.consented
	denied := p.accessDenied
	paused := p.paused
	pauseAcked := p.pauseAcked
	pausedUntil := p.pausedUntil
	hasScopes := p.hasScopes()
	prevState := p.lastReportedState
	prevSys := p.lastReportedSysID
	lastHB := p.lastHeartbeat
	p.mu.Unlock()

	if !auth || !hasScopes || !eligible || !consented || denied {
		p.shipsTimeout.Clear()
		if denied {
			p.tryRevalidateAccount(ctx, now)
		}
		p.emit(p.Status())
		return
	}
	if paused {
		p.shipsTimeout.Clear()
		if !pauseAcked {
			var pausedUntilMS *int64
			if !pausedUntil.IsZero() {
				ms := pausedUntil.UnixMilli()
				pausedUntilMS = &ms
			}
			p.sendTransition(ctx, arsenal.PresenceReportRequest{
				Status:        "paused",
				PausedUntil:   pausedUntilMS,
				HelperVersion: p.helperVersion,
			})
		} else {
			p.emit(p.Status())
		}
		return
	}

	shouldOnline := snap.ClientRunning &&
		snap.SameLocationCLI &&
		snap.SelectedPaired &&
		!snap.CharacterMismatch &&
		snap.CurrentSystemID != "" &&
		snap.CurrentSystemName != ""

	if !shouldOnline {
		p.shipsTimeout.Clear()
		if prevState == "online" {
			p.sendTransition(ctx, arsenal.PresenceReportRequest{Status: "offline", HelperVersion: p.helperVersion})
		} else {
			p.emit(p.Status())
		}
		return
	}

	systemChanged := snap.CurrentSystemID != prevSys
	heartbeatDue := lastHB.IsZero() || now.Sub(lastHB) >= p.heartbeatEvery
	debounced := prevState != "online" || lastHB.IsZero() || now.Sub(lastHB) >= p.systemDebounce
	if !(heartbeatDue || (systemChanged && debounced)) {
		return
	}

	req := arsenal.PresenceReportRequest{
		Status:          "online",
		SolarSystemID:   snap.CurrentSystemID,
		SolarSystemName: snap.CurrentSystemName,
		HelperVersion:   p.helperVersion,
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := p.target.ReportPresence(reqCtx, req)
	if err != nil {
		p.recordFailure(err, now)
		return
	}
	p.breaker.RecordSuccess()

	ships := p.loadShipsIfDue(ctx, snap.SelectedCharacter, now)
	p.shipsTimeout.MaybeStage()
	entries := mergeProximity(resp.Proximity, ships)

	p.mu.Lock()
	p.lastReportedState = "online"
	p.lastReportedSysID = snap.CurrentSystemID
	p.lastHeartbeat = now
	p.lastError = ""
	p.proximity = entries
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)
}

func (p *PresenceReporter) sendTransition(ctx context.Context, req arsenal.PresenceReportRequest) {
	if p.target == nil || p.breaker.Snapshot().CircuitOpen {
		return
	}
	now := p.now()
	p.mu.Lock()
	canSend := p.authenticated && p.eligible && p.consented && !p.accessDenied && p.hasScopes()
	p.mu.Unlock()
	if !canSend {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := p.target.ReportPresence(reqCtx, req); err != nil {
		p.recordFailure(err, now)
		return
	}
	p.breaker.RecordSuccess()
	p.mu.Lock()
	p.lastReportedState = req.Status
	p.lastHeartbeat = now
	p.lastError = ""
	if req.Status == "paused" && p.paused {
		p.pauseAcked = true
	}
	if req.Status != "online" {
		p.proximity = nil
	}
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)
}

func (p *PresenceReporter) recordFailure(err error, now time.Time) {
	if arsenal.IsCharacterAccessDenied(err) {
		p.recordAccessDenied(err, now)
		return
	}
	log.Printf("WARN telemetry presence update failed: %v", err)
	snap := p.breaker.RecordFailure(err, now)
	p.mu.Lock()
	p.lastError = err.Error()
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)
	// Isolated timeouts are handled by this loop's breaker backoff; only report once the breaker trips.
	if isRequestTimeout(err) && !snap.CircuitOpen {
		return
	}
	if p.errors != nil {
		p.errors.Report(ErrorReport{
			Category:  "presence",
			ErrorCode: "presence_update_failed",
			Summary:   presenceErrorSummary(err),
		})
	}
}

func isRequestTimeout(err error) bool {
	var netErr net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
}

func presenceErrorSummary(err error) string {
	var apiErr *arsenal.APIError
	if errors.As(err, &apiErr) && apiErr.RequestBody != "" {
		sanitized := *apiErr
		sanitized.RequestBody = ""
		return sanitized.Error()
	}
	return err.Error()
}

func (p *PresenceReporter) recordAccessDenied(err error, now time.Time) {
	var apiErr *arsenal.APIError
	code := "access_denied"
	if errors.As(err, &apiErr) && strings.TrimSpace(apiErr.Code) != "" {
		code = strings.ToLower(strings.TrimSpace(apiErr.Code))
	}
	// Log only the normalized server error code — never tokens, character names, or raw bodies.
	log.Printf("WARN telemetry presence access denied (%s)", code)

	p.mu.Lock()
	p.accessDenied = true
	p.accountGeneration++
	p.accessRetryAt = time.Time{}
	if code == "invalid_token" {
		p.accessRetryAt = now.Add(accountRecheckInterval)
	}
	p.lastReportedState = ""
	p.lastReportedSysID = ""
	p.lastHeartbeat = time.Time{}
	p.proximity = nil
	p.cachedShips = nil
	p.cachedShipsChar = ""
	p.lastShipsRead = time.Time{}
	p.shipsTimeout.Clear()
	switch code {
	case "telemetry_consent_required":
		p.consented = false
		p.lastError = "Telemetry consent required — re-enable status reporting to continue"
	case "telemetry_not_eligible":
		p.eligible = false
		p.lastError = "Character is not eligible for status reporting — reconnect in Reapers Arsenal"
	default:
		if !p.accessRetryAt.IsZero() && p.revalidate != nil {
			p.lastError = "Character access denied — checking again automatically; reconnect if this persists"
		} else {
			p.lastError = "Character access denied — reconnect your Reapers Arsenal account to resume status reporting"
		}
	}
	st := p.buildStatusLocked(now)
	p.mu.Unlock()
	p.emit(st)
}

func (p *PresenceReporter) tryRevalidateAccount(ctx context.Context, now time.Time) {
	if p.revalidate == nil {
		return
	}
	p.mu.Lock()
	if !p.accessDenied || p.accessRetryAt.IsZero() || now.Before(p.accessRetryAt) ||
		!p.authenticated || !p.eligible || !p.consented || p.paused || !p.hasScopes() {
		p.mu.Unlock()
		return
	}
	p.accessRetryAt = now.Add(accountRecheckInterval)
	generation := p.accountGeneration
	p.mu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !p.revalidate(checkCtx) || checkCtx.Err() != nil {
		return
	}

	p.mu.Lock()
	if p.accountGeneration != generation || p.paused || !p.hasScopes() {
		p.mu.Unlock()
		return
	}
	p.accessDenied = false
	p.accessRetryAt = time.Time{}
	p.lastError = ""
	p.mu.Unlock()
	p.Trigger() // A fresh step checks the current game snapshot and consent again.
}

func (p *PresenceReporter) loadShipsIfDue(ctx context.Context, charName string, now time.Time) []ghost.VisibleShip {
	if p.ships == nil || charName == "" {
		p.mu.Lock()
		p.cachedShips = nil
		p.cachedShipsChar = ""
		p.lastShipsRead = time.Time{}
		p.mu.Unlock()
		return nil
	}
	p.mu.Lock()
	sameChar := strings.EqualFold(p.cachedShipsChar, charName)
	if !sameChar {
		p.cachedShips = nil
		p.cachedShipsChar = ""
		p.lastShipsRead = time.Time{}
	}
	fresh := sameChar && !p.lastShipsRead.IsZero() && now.Sub(p.lastShipsRead) < p.shipsEvery
	cached := p.cachedShips
	p.mu.Unlock()
	if fresh {
		return cached
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ships, err := p.ships.ListVisibleShips(reqCtx, charName)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		if ghost.IsClientUnavailable(err) {
			p.shipsTimeout.Clear()
			log.Printf("INFO telemetry list_ships unavailable: %v", err)
			p.mu.Lock()
			p.cachedShips = nil
			p.cachedShipsChar = ""
			p.lastShipsRead = time.Time{}
			p.mu.Unlock()
			return nil
		}
		if ghost.IsPipeTimeout(err) {
			log.Printf("WARN telemetry list_ships (pipe_timeout): %v", err)
			p.shipsTimeout.Record()
			return cached
		}
		p.shipsTimeout.Clear()
		log.Printf("WARN telemetry list_ships: %v", err)
		if p.errors != nil {
			p.errors.Report(ErrorReport{
				Category:  "location",
				ErrorCode: "list_ships_failed",
				Summary:   err.Error(),
			})
		}
		return cached
	}
	p.shipsTimeout.Clear()
	p.mu.Lock()
	p.cachedShips = ships
	p.cachedShipsChar = charName
	p.lastShipsRead = now
	p.mu.Unlock()
	return ships
}

func (p *PresenceReporter) shipsExpected() bool {
	p.mu.Lock()
	ok := p.authenticated && p.eligible && p.consented && !p.accessDenied && !p.paused && p.hasScopes()
	snapFn := p.snapshotFn
	p.mu.Unlock()
	if !ok || snapFn == nil {
		return false
	}
	snap := snapFn()
	return snap.ClientRunning &&
		snap.SameLocationCLI &&
		snap.SelectedPaired &&
		!snap.CharacterMismatch &&
		snap.CurrentSystemID != "" &&
		snap.CurrentSystemName != ""
}

func (p *PresenceReporter) hasScopes() bool {
	if p.scopes == nil {
		return false
	}
	return p.scopes.HasScope("telemetry:write") && p.scopes.HasScope("proximity:read")
}

func (p *PresenceReporter) buildStatusLocked(now time.Time) Status {
	br := p.breaker.Snapshot()
	hasScopes := p.hasScopes()
	state := "offline"
	switch {
	case !p.authenticated:
		state = "offline"
	case !p.eligible:
		state = "ineligible"
	case !hasScopes || !p.consented:
		state = "opt_in_required"
	case p.paused:
		state = "paused"
	case p.lastReportedState == "online" && !p.lastHeartbeat.IsZero() && now.Sub(p.lastHeartbeat) <= ServerOfflineAfter:
		state = "online"
	}

	showWarning := p.authenticated && p.eligible && hasScopes && p.consented && !p.paused &&
		(p.warningDismissedAt.IsZero() || now.Sub(p.warningDismissedAt) >= WarningInterval)
	showUpgrade := p.authenticated && p.eligible && (!hasScopes || !p.consented) && !p.upgradeDismissed

	errCount := 0
	var pendingErrors []PendingErrorReport
	var errCircuitOpen bool
	var errCircuitError string
	if p.errors != nil {
		errCount = p.errors.ReportedCount()
		pendingErrors = p.errors.Pending()
		errBr := p.errors.BreakerSnapshot()
		errCircuitOpen = errBr.CircuitOpen
		errCircuitError = errBr.CircuitError
	}

	var prox []ProximityEntry
	if state == "online" && len(p.proximity) > 0 {
		prox = make([]ProximityEntry, len(p.proximity))
		copy(prox, p.proximity)
	} else {
		prox = []ProximityEntry{}
	}

	st := Status{
		State:               state,
		HasScopes:           hasScopes,
		Eligible:            p.eligible,
		Consented:           p.consented,
		Paused:              p.paused,
		ShowWarning:         showWarning,
		ShowUpgradeModal:    showUpgrade,
		LastError:           p.lastError,
		Proximity:           prox,
		ConsecutiveFailures: br.ConsecutiveFailures,
		CircuitOpen:         br.CircuitOpen,
		CircuitError:        br.CircuitError,
		ErrorsReportedCount: errCount,
		PendingErrors:       pendingErrors,
		ErrorCircuitOpen:    errCircuitOpen,
		ErrorCircuitError:   errCircuitError,
	}
	if p.paused && !p.pausedUntil.IsZero() {
		st.PausedUntil = p.pausedUntil.UTC().Format(time.RFC3339)
	}
	if !p.lastHeartbeat.IsZero() {
		st.LastHeartbeatAt = p.lastHeartbeat.UTC().Format(time.RFC3339)
	}
	return st
}

func (p *PresenceReporter) emit(st Status) {
	if p.onStatus != nil {
		p.onStatus(st)
	}
}

func mergeProximity(pilots []arsenal.ProximityPilot, ships []ghost.VisibleShip) []ProximityEntry {
	byID := make(map[string]ghost.VisibleShip, len(ships))
	byName := make(map[string]ghost.VisibleShip, len(ships))
	for _, s := range ships {
		if s.PilotID != "" {
			byID[s.PilotID] = s
		}
		if s.PilotName != "" {
			byName[strings.ToLower(s.PilotName)] = s
		}
	}

	out := make([]ProximityEntry, 0, len(pilots))
	for _, pilot := range pilots {
		entry := ProximityEntry{
			CharacterID:     pilot.CharacterID,
			GameID:          pilot.GameID,
			CharacterName:   pilot.CharacterName,
			SolarSystemID:   pilot.SolarSystemID,
			SolarSystemName: pilot.SolarSystemName,
			LastSeenAt:      pilot.LastSeenAt,
			DistanceLY:      0,
		}
		if s, ok := byID[pilot.GameID]; ok && pilot.GameID != "" {
			entry.VisibleOnGrid = true
			entry.DistanceM = s.DistanceM
		} else if s, ok := byName[strings.ToLower(pilot.CharacterName)]; ok {
			entry.VisibleOnGrid = true
			entry.DistanceM = s.DistanceM
		}
		out = append(out, entry)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].VisibleOnGrid != out[j].VisibleOnGrid {
			return out[i].VisibleOnGrid
		}
		return strings.ToLower(out[i].CharacterName) < strings.ToLower(out[j].CharacterName)
	})
	return out
}
