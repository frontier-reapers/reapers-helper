package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/fitting"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/procwatch"
	"github.com/frontier-reapers/reapers-helper/internal/syncer"
	"github.com/frontier-reapers/reapers-helper/internal/tray"
	"github.com/frontier-reapers/reapers-helper/internal/updater"
	"github.com/frontier-reapers/reapers-helper/internal/version"
)

// AppState is the complete snapshot pushed to the Wails WebView UI.
type AppState struct {
	Version           string                    `json:"version"`
	Origin            string                    `json:"origin"`
	Connected         bool                      `json:"connected"`
	AuthBusy          bool                      `json:"authBusy"`
	AuthError         string                    `json:"authError,omitempty"`
	Account           *arsenal.AccountCharacter `json:"account,omitempty"`
	GrantedScopes     []string                  `json:"grantedScopes,omitempty"`
	CharacterMismatch bool                      `json:"characterMismatch"`
	MinimizeToTray    bool                      `json:"minimizeToTray"`
	Sync              syncer.Status             `json:"sync"`
	Update            updater.Status            `json:"update"`
}

// SitrepFormInput is submitted by the basic SITREP submission form.
type SitrepFormInput struct {
	LocationSystemID string `json:"locationSystemId"`
	SubjectName      string `json:"subjectName"`
	AssemblyID       string `json:"assemblyId"`
	ObservedFact     string `json:"observedFact"`
	ObservedAtISO    string `json:"observedAtIso"`
	EvidenceNote     string `json:"evidenceNote"`
}

// FitSubmitInput is submitted by the Submit Current Fit panel.
type FitSubmitInput struct {
	Name  string `json:"name"`
	Notes string `json:"notes"`
}

// App is bound to the Wails v2 frontend.
type App struct {
	cfg      config.Config
	oauthMgr *oauth.Manager
	api      *arsenal.Client
	ghost    *ghost.Client
	sync     *syncer.Syncer
	updater  *updater.Updater

	mu           sync.Mutex
	ctx          context.Context
	loopStop     context.CancelFunc
	sigStop      func()
	iconCleanup  func()
	trayHandle   *tray.Handle
	trayActive   bool
	quitting     bool
	connected    bool
	authBusy     bool
	authError    string
	account      *arsenal.AccountCharacter
	emitFn       func(event string, data any)
	startTrayFn  func(tray.Options) (*tray.Handle, error)
	hideWindowFn func()
	showWindowFn func()
	quitFn       func()
	exitFn       func(int)
}

// NewApp wires up production dependencies for the desktop GUI.
func NewApp(cfg config.Config) *App {
	store := keychain.NewOSStore()
	oauthMgr := oauth.NewManager(oauth.Options{
		Origin: cfg.Origin,
		Store:  store,
	})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	cli := ghost.ResolveCLI(cfg.GhostCLI, cfg.Server)
	ghostClient := ghost.NewClient(cli, cfg.ProgramName, cfg.GhostScopes, ghost.ExecRunner{})
	upd := updater.New(updater.Options{
		Enabled:        cfg.AutoUpdate,
		Repo:           cfg.UpdateRepo,
		CurrentVersion: version.Version,
		CheckInterval:  cfg.UpdateCheckInterval,
	})
	return newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, procwatch.NewOSChecker(), upd)
}

func newAppWithDeps(
	cfg config.Config,
	oauthMgr *oauth.Manager,
	apiClient *arsenal.Client,
	ghostClient *ghost.Client,
	proc procwatch.Checker,
	upd *updater.Updater,
) *App {
	a := &App{
		cfg:         cfg,
		oauthMgr:    oauthMgr,
		api:         apiClient,
		ghost:       ghostClient,
		updater:     upd,
		startTrayFn: tray.Start,
	}
	if upd != nil {
		upd.SetOnStatus(func(_ updater.Status) {
			a.emitState()
		})
	}
	a.sync = syncer.New(syncer.Options{
		ProcChecker:         proc,
		Ghost:               ghostClient,
		Arsenal:             apiClient,
		Scopes:              oauthMgr,
		PollInterval:        cfg.PollInterval,
		ClientCheckInterval: cfg.ClientCheckInterval,
		OnStatus: func(_ syncer.Status) {
			a.emitState()
		},
	})
	return a
}

// startup is called by Wails when the application starts.
func (a *App) startup(ctx context.Context) {
	iconCleanup := applyWindowIcon()

	a.mu.Lock()
	a.ctx = ctx
	a.iconCleanup = iconCleanup
	if a.emitFn == nil {
		a.emitFn = func(event string, data any) {
			runtime.EventsEmit(ctx, event, data)
		}
	}
	if a.hideWindowFn == nil {
		a.hideWindowFn = func() {
			runtime.WindowHide(ctx)
		}
	}
	if a.showWindowFn == nil {
		a.showWindowFn = func() {
			runtime.WindowUnminimise(ctx)
			runtime.WindowShow(ctx)
			focusMainWindow()
		}
	}
	if a.quitFn == nil {
		a.quitFn = func() {
			runtime.Quit(ctx)
		}
	}
	startTray := a.startTrayFn
	loopCtx, cancel := context.WithCancel(ctx)
	a.loopStop = cancel
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	a.sigStop = func() {
		signal.Stop(sigCh)
	}
	a.mu.Unlock()

	go a.watchSignals(loopCtx, sigCh)

	if startTray != nil {
		handle, err := startTray(tray.Options{
			Title:           "Reapers Helper",
			Tooltip:         "Reapers Helper",
			IconPNG:         appIcon,
			WindowsIconData: windowsTrayIconEntry,
			OnShow:          a.ShowWindow,
			OnQuit:          a.Quit,
		})
		if err == nil && handle != nil {
			a.mu.Lock()
			a.trayHandle = handle
			a.trayActive = true
			a.mu.Unlock()
		} else {
			log.Printf("WARN system tray unavailable (%v); closing window will exit", err)
			a.mu.Lock()
			a.trayActive = false
			a.mu.Unlock()
		}
	}

	go a.restoreSession(loopCtx)
	go a.sync.Run(loopCtx)
	if a.updater != nil {
		a.updater.SetOnRestart(func() {
			a.Quit()
			time.AfterFunc(5*time.Second, func() {
				os.Exit(0)
			})
		})
		go a.updater.Run(loopCtx)
	}
}

// beforeClose intercepts window close requests and minimizes to the system tray
// unless Quit has been explicitly requested or minimize-to-tray is disabled/unavailable.
func (a *App) beforeClose(_ context.Context) bool {
	a.mu.Lock()
	shouldHide := !a.quitting && a.cfg.MinimizeToTray && a.trayActive
	hide := a.hideWindowFn
	a.mu.Unlock()
	if shouldHide {
		if hide != nil {
			hide()
		}
		return true
	}
	return false
}

// ShowWindow restores and focuses the main Reapers Helper window.
func (a *App) ShowWindow() {
	a.mu.Lock()
	show := a.showWindowFn
	a.mu.Unlock()
	if show != nil {
		show()
	}
}

// Quit explicitly terminates Reapers Helper instead of minimizing to the tray.
func (a *App) Quit() {
	a.mu.Lock()
	a.quitting = true
	quit := a.quitFn
	a.mu.Unlock()
	if quit != nil {
		quit()
	}
}

// watchSignals ensures OS termination signals (Ctrl+C / SIGTERM) set quitting=true
// so beforeClose does not intercept the quit and minimize to the system tray.
func (a *App) watchSignals(ctx context.Context, sigCh <-chan os.Signal) {
	select {
	case <-ctx.Done():
		return
	case <-sigCh:
		a.Quit()
	}

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-sigCh:
	case <-timer.C:
	}

	a.shutdown(context.Background())
	a.mu.Lock()
	exitFn := a.exitFn
	a.mu.Unlock()
	if exitFn != nil {
		exitFn(0)
		return
	}
	os.Exit(0)
}

// shutdown is called by Wails before the application exits.
func (a *App) shutdown(_ context.Context) {
	a.mu.Lock()
	cancel := a.loopStop
	a.loopStop = nil
	sigStop := a.sigStop
	a.sigStop = nil
	iconCleanup := a.iconCleanup
	a.iconCleanup = nil
	trayHandle := a.trayHandle
	a.trayHandle = nil
	a.trayActive = false
	a.mu.Unlock()
	if sigStop != nil {
		sigStop()
	}
	if cancel != nil {
		cancel()
	}
	if trayHandle != nil {
		trayHandle.Stop()
	}
	if iconCleanup != nil {
		iconCleanup()
	}
}

func (a *App) restoreSession(ctx context.Context) {
	if _, err := a.oauthMgr.Load(); err != nil {
		a.emitState()
		return
	}
	acct, err := a.api.GetAccountCharacter(ctx)
	if err != nil {
		log.Printf("ERROR login GetAccountCharacter: %v", err)
		a.mu.Lock()
		a.connected = false
		a.account = nil
		if !errors.Is(err, oauth.ErrNotAuthenticated) {
			log.Printf("ERROR restoreSession: %v", err)
			a.authError = "Session expired or unreachable — please log in again."
		}
		a.mu.Unlock()
		a.sync.SetAuthenticated(false, "")
		a.emitState()
		return
	}
	a.mu.Lock()
	a.connected = true
	a.account = acct
	a.authError = ""
	a.mu.Unlock()
	a.sync.SetAuthenticated(true, acct.Name)
	a.emitState()
}

// GetState returns the current application connection, identity, sync, and update status.
func (a *App) GetState() AppState {
	syncSt := a.sync.Status()
	updSt := updater.Status{
		State:          "disabled",
		CurrentVersion: version.Version,
	}
	if a.updater != nil {
		updSt = a.updater.Status()
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	var acctCopy *arsenal.AccountCharacter
	if a.account != nil {
		cp := *a.account
		acctCopy = &cp
	}
	mismatch := acctCopy != nil && syncSt.SelectedCharacter != "" &&
		!strings.EqualFold(acctCopy.Name, syncSt.SelectedCharacter)

	return AppState{
		Version:           version.Version,
		Origin:            a.cfg.Origin,
		Connected:         a.connected,
		AuthBusy:          a.authBusy,
		AuthError:         a.authError,
		Account:           acctCopy,
		GrantedScopes:     a.oauthMgr.GrantedScopes(),
		CharacterMismatch: mismatch,
		MinimizeToTray:    a.cfg.MinimizeToTray && a.trayActive,
		Sync:              syncSt,
		Update:            updSt,
	}
}

func (a *App) emitState() {
	a.mu.Lock()
	fn := a.emitFn
	a.mu.Unlock()
	if fn != nil {
		fn("state:updated", a.GetState())
	}
}

// Login starts the OAuth 2.1 PKCE browser sign-in flow and loads the connected character.
func (a *App) Login() (AppState, error) {
	a.mu.Lock()
	if a.authBusy {
		a.mu.Unlock()
		return a.GetState(), errors.New("login already in progress")
	}
	a.authBusy = true
	a.authError = ""
	baseCtx := a.ctx
	a.mu.Unlock()
	a.emitState()

	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
	defer cancel()

	_, err := a.oauthMgr.Login(ctx)
	if err != nil {
		log.Printf("ERROR login: %v", err)
		a.mu.Lock()
		a.authBusy = false
		a.authError = err.Error()
		a.mu.Unlock()
		a.emitState()
		return a.GetState(), err
	}

	acct, err := a.api.GetAccountCharacter(ctx)
	if err != nil {
		log.Printf("ERROR login GetAccountCharacter: %v", err)
		a.mu.Lock()
		a.authBusy = false
		a.connected = false
		a.account = nil
		a.authError = "Login succeeded but failed to load character: " + err.Error()
		a.mu.Unlock()
		a.emitState()
		return a.GetState(), err
	}

	a.mu.Lock()
	a.authBusy = false
	a.connected = true
	a.account = acct
	a.authError = ""
	a.mu.Unlock()

	a.sync.SetAuthenticated(true, acct.Name)
	a.emitState()
	return a.GetState(), nil
}

// Logout revokes the OAuth grant and clears all secrets from the OS keychain.
func (a *App) Logout() (AppState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := a.oauthMgr.Logout(ctx)

	a.mu.Lock()
	a.connected = false
	a.account = nil
	a.authBusy = false
	if err != nil {
		log.Printf("WARN logout revoke: %v", err)
		a.authError = "Logged out locally (server revoke warning: " + err.Error() + ")"
	} else {
		a.authError = ""
	}
	a.mu.Unlock()

	a.sync.SetAuthenticated(false, "")
	a.emitState()
	return a.GetState(), err
}

// PairGhostProtocol triggers read-only (`observe`) pairing with the selected local character.
func (a *App) PairGhostProtocol(character string) (AppState, error) {
	charName := strings.TrimSpace(character)
	if charName == "" {
		charName = a.sync.Status().SelectedCharacter
	}
	if charName == "" {
		return a.GetState(), errors.New("no running EVE Frontier character detected")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()

	if err := a.ghost.Pair(ctx, charName); err != nil {
		log.Printf("ERROR pair ghostprotocol (%s): %v", charName, err)
		return a.GetState(), err
	}
	a.sync.SyncOnce(ctx)
	a.emitState()
	return a.GetState(), nil
}

// SelectGameCharacter selects which running EVE Frontier client character to read from.
func (a *App) SelectGameCharacter(name string) AppState {
	a.sync.SelectCharacter(name)
	return a.GetState()
}

// SetSyncPaused pauses or resumes background syncing.
func (a *App) SetSyncPaused(paused bool) AppState {
	a.sync.SetPaused(paused)
	return a.GetState()
}

// SyncNow triggers an immediate background check and sync pass.
func (a *App) SyncNow() AppState {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	a.sync.SyncOnce(ctx)
	a.emitState()
	return a.GetState()
}

// GetFittingCatalog returns the embedded Stillness static part and module catalog JSON
// for the on-demand 3D fitting preview modal.
func (a *App) GetFittingCatalog() string {
	return string(fitting.RawCatalogJSON())
}

// InspectCurrentFit reads the active ship's sections, modules, and links from GhostProtocol
// and previews whether it maps onto Reapers Arsenal's composite v3 fitting schema.
func (a *App) InspectCurrentFit(input FitSubmitInput) (fitting.Inspection, error) {
	st := a.sync.Status()
	if !st.ClientRunning {
		return fitting.Inspection{}, errors.New("EVE Frontier client is not running")
	}
	if st.SelectedCharacter == "" || !st.SelectedPaired {
		return fitting.Inspection{}, errors.New("pair GhostProtocol (observe scope) with an active character first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	snap, err := a.ghost.GetShipSnapshot(ctx, st.SelectedCharacter)
	if err != nil {
		log.Printf("ERROR inspect fit: %v", err)
		return fitting.Inspection{}, err
	}
	return fitting.BuildFromSnapshot(snap, input.Name, input.Notes), nil
}

// SubmitCurrentFit reads the current ship fit from GhostProtocol and submits it to POST /api/fittings.
func (a *App) SubmitCurrentFit(input FitSubmitInput) (*arsenal.SavedFittingSummary, error) {
	if !a.oauthMgr.HasScope("fittings:write") {
		return nil, errors.New("missing fittings:write OAuth scope — log out and log in again to grant it")
	}
	insp, err := a.InspectCurrentFit(input)
	if err != nil {
		return nil, err
	}
	if !insp.CanSubmit || insp.Payload == nil {
		return nil, errors.New(insp.DeferredReason)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	saved, err := a.api.CreateFitting(ctx, *insp.Payload)
	if err != nil {
		log.Printf("ERROR submit fit: %v", err)
		return nil, err
	}
	return saved, nil
}

// SubmitSitrep submits a new intel SITREP via POST /api/intel/sitreps (submission only; no viewing UI).
func (a *App) SubmitSitrep(input SitrepFormInput) (*arsenal.SitrepReceipt, error) {
	if !a.oauthMgr.HasScope("intel:write") {
		return nil, errors.New("missing intel:write OAuth scope — log out and log in again to grant it")
	}
	fact := strings.TrimSpace(input.ObservedFact)
	if fact == "" {
		return nil, errors.New("observed fact is required")
	}

	observedAt := time.Now().UTC().UnixMilli()
	if raw := strings.TrimSpace(input.ObservedAtISO); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			// Accept datetime-local format (YYYY-MM-DDTHH:MM) treated as UTC.
			parsed, err = time.Parse("2006-01-02T15:04", raw)
			if err != nil {
				return nil, fmt.Errorf("invalid observed time: %w", err)
			}
		}
		observedAt = parsed.UTC().UnixMilli()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	worlds, err := a.api.GetWorlds(ctx)
	if err != nil {
		log.Printf("ERROR submit sitrep GetWorlds: %v", err)
		return nil, fmt.Errorf("resolve active world: %w", err)
	}
	if worlds.ActiveWorldID == "" {
		log.Printf("ERROR submit sitrep: reapers-arsenal has no active world")
		return nil, errors.New("reapers-arsenal has no active world")
	}

	req := arsenal.SitrepSubmitRequest{
		ObservedFact: fact,
		ObservedAt:   observedAt,
	}
	if loc := strings.TrimSpace(input.LocationSystemID); loc != "" {
		req.LocationSystemID = &loc
	}
	if subj := strings.TrimSpace(input.SubjectName); subj != "" {
		req.SubjectName = &subj
	}
	if asm := strings.TrimSpace(input.AssemblyID); asm != "" {
		req.AssemblyID = &asm
	}
	if note := strings.TrimSpace(input.EvidenceNote); note != "" {
		req.EvidenceNote = &note
	}

	fence := arsenal.WorldFence{WorldID: worlds.ActiveWorldID, Version: worlds.Version}
	idem := randomIdemKey("sitrep")
	receipt, err := a.api.SubmitSitrep(ctx, fence, req, idem)
	if err != nil {
		log.Printf("ERROR submit sitrep: %v", err)
		return nil, err
	}
	return receipt, nil
}

func randomIdemKey(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}
