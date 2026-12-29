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
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/frontier-reapers/go-ghostprotocol/procwatch"
	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/fitting"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/intel"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/syncer"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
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
	LastLogout        *oauth.LogoutOutcome      `json:"lastLogout,omitempty"`
	Account           *arsenal.AccountCharacter `json:"account,omitempty"`
	GrantedScopes     []string                  `json:"grantedScopes,omitempty"`
	CharacterMismatch bool                      `json:"characterMismatch"`
	MinimizeToTray    bool                      `json:"minimizeToTray"`
	Settings          config.Settings           `json:"settings"`
	CLIEnvOverride    bool                      `json:"cliEnvOverride"`
	Sync              syncer.Status             `json:"sync"`
	Telemetry         telemetry.Status          `json:"telemetry"`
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
	cfg           config.Config
	oauthMgr      *oauth.Manager
	api           *arsenal.Client
	ghost         *ghost.Client
	sync          *syncer.Syncer
	telemetry     *telemetry.PresenceReporter
	errorReporter *telemetry.ErrorReporter
	updater       *updater.Updater
	prefill       *intel.Prefill

	openURLFn     func(string) error
	readWindowFn  func() (windowReading, bool)
	setPositionFn func(x, y int)
	screenSizeFn  func() (int, int)

	mu               sync.Mutex
	prefsMu          sync.Mutex
	ctx              context.Context
	loopStop         context.CancelFunc
	sigStop          func()
	iconCleanup      func()
	releaseLockFn    func()
	trayHandle       *tray.Handle
	trayActive       bool
	quitting         bool
	connected        bool
	authBusy         bool
	loginCancel      context.CancelFunc
	authError        string
	lastLogout       *oauth.LogoutOutcome
	account          *arsenal.AccountCharacter
	prefsPath        string
	prefs            config.Preferences
	proc             procwatch.Checker
	emitFn           func(event string, data any)
	startTrayFn      func(tray.Options) (*tray.Handle, error)
	hideWindowFn     func()
	showWindowFn     func()
	quitFn           func()
	exitFn           func(int)
	openFileDialogFn func(runtime.OpenDialogOptions) (string, error)
}

// NewApp wires up production dependencies for the desktop GUI.
func NewApp(cfg config.Config) *App {
	store := keychain.NewOSStore()
	oauthMgr := oauth.NewManager(oauth.Options{
		Origin: cfg.Origin,
		Store:  store,
	})
	apiClient := arsenal.NewClient(cfg.Origin, oauthMgr, nil)
	prefsPath := config.DefaultPreferencesPath()
	prefs := config.LoadPreferences(prefsPath)
	proc := procwatch.NewOSChecker()
	cli := resolveInitialCLI(cfg, &prefs, prefsPath, proc)
	ghostClient := ghost.NewClient(cli, cfg.ProgramName, cfg.GhostScopes, ghost.ExecRunner{})
	upd := updater.New(updater.Options{
		Enabled:        cfg.AutoUpdate,
		Repo:           cfg.UpdateRepo,
		CurrentVersion: version.Version,
		StoreProductID: version.StoreProductID,
		CheckInterval:  cfg.UpdateCheckInterval,
	})
	a := newAppWithDeps(cfg, oauthMgr, apiClient, ghostClient, proc, upd)
	a.applyPreferences(prefsPath, prefs)
	return a
}

func (a *App) applyPreferences(prefsPath string, prefs config.Preferences) {
	a.prefsMu.Lock()
	a.prefsPath = prefsPath
	a.prefs = prefs
	a.prefsMu.Unlock()
	if a.sync != nil {
		a.sync.SetPaused(prefs.SyncPaused)
	}
	a.initTelemetry(prefs)
}

func (a *App) initTelemetry(prefs config.Preferences) {
	a.telemetry = telemetry.NewPresenceReporter(telemetry.PresenceOptions{
		Target:             a.api,
		Scopes:             a.oauthMgr,
		Ships:              ghostShipsAdapter{client: a.ghost},
		Errors:             a.errorReporter,
		Snapshot:           a.telemetrySnapshot,
		RevalidateAccount:  a.revalidateTelemetryAccount,
		HelperVersion:      version.Version,
		Paused:             prefs.TelemetryPaused,
		PausedUntil:        prefs.TelemetryPausedUntil,
		WarningDismissedAt: prefs.TelemetryWarningDismissedAt,
		UpgradeDismissed:   prefs.TelemetryUpgradeDismissed,
		OnStatus: func(_ telemetry.Status) {
			a.emitState()
		},
	})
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
		proc:        proc,
		startTrayFn: tray.Start,
	}
	if ghostClient != nil {
		a.prefill = intel.NewPrefill(ghostClient, nil)
	}
	if upd != nil {
		upd.SetOnStatus(func(_ updater.Status) {
			a.emitState()
		})
	}
	a.errorReporter = telemetry.NewErrorReporter(telemetry.ErrorReporterOptions{
		Sink:          apiClient,
		Scopes:        oauthMgr,
		HelperVersion: version.Version,
		OnChange: func() {
			a.emitState()
		},
	})
	a.sync = syncer.New(syncer.Options{
		ProcChecker:         proc,
		Ghost:               ghostClient,
		Arsenal:             apiClient,
		Scopes:              oauthMgr,
		ResolveClientCLI:    a.resolveClientCLI,
		PollInterval:        cfg.PollInterval,
		ClientCheckInterval: cfg.ClientCheckInterval,
		OnStatus: func(_ syncer.Status) {
			a.refreshRedactorNames()
			if a.telemetry != nil {
				a.telemetry.Trigger()
			}
			a.emitState()
		},
		OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
			a.errorReporter.Report(telemetry.ErrorReport{
				Category:  category,
				ErrorCode: errorCode,
				Summary:   summary,
				Detail:    detail,
			})
		},
	})
	a.initTelemetry(config.Preferences{})
	return a
}

func resolveInitialCLI(cfg config.Config, prefs *config.Preferences, prefsPath string, proc procwatch.Checker) ghost.ResolvedCLI {
	if strings.TrimSpace(cfg.GhostCLI) != "" {
		return ghost.ResolveCLI(cfg.GhostCLI, cfg.Server)
	}
	if prefs != nil && prefs.GhostCLI != "" && regularFileExists(prefs.GhostCLI) {
		return ghost.ResolveCLI(prefs.GhostCLI, cfg.Server)
	}
	if det, ok := proc.(procwatch.ClientDetector); ok {
		if running, exePath := det.DetectClient(); running && exePath != "" {
			if cli, found := ghost.ResolveCLIFromClientExe(exePath, cfg.Server); found {
				if prefs != nil && prefs.DetectedGhostCLI != cli.Path {
					prefs.DetectedGhostCLI = cli.Path
					savePrefsBestEffort(prefsPath, *prefs)
				}
				return cli
			}
		}
	}
	if prefs != nil && prefs.DetectedGhostCLI != "" && regularFileExists(prefs.DetectedGhostCLI) {
		cli := ghost.ResolveCLI(prefs.DetectedGhostCLI, cfg.Server)
		cli.Explicit = false
		return cli
	}
	return ghost.ResolveCLI("", cfg.Server)
}

func regularFileExists(path string) bool {
	st, err := os.Stat(strings.TrimSpace(path))
	return err == nil && !st.IsDir()
}

func savePrefsBestEffort(path string, prefs config.Preferences) {
	if path == "" {
		return
	}
	if err := config.SavePreferences(path, prefs); err != nil {
		log.Printf("WARN save preferences %q: %v", path, err)
	}
}

func (a *App) resolveClientCLI(clientExePath string) (ghost.ResolvedCLI, bool) {
	if strings.TrimSpace(a.cfg.GhostCLI) != "" {
		return a.ghost.CLI(), false
	}
	current := a.ghost.CLI()
	if current.Explicit && current.Exists {
		return current, false
	}
	resolved, ok := ghost.ResolveCLIFromClientExe(clientExePath, a.cfg.Server)
	if !ok {
		return current, false
	}
	if resolved.Path == current.Path && current.Exists {
		return current, false
	}
	a.ghost.SetCLI(resolved)
	a.prefsMu.Lock()
	if a.prefs.DetectedGhostCLI != resolved.Path {
		a.prefs.DetectedGhostCLI = resolved.Path
		savePrefsBestEffort(a.prefsPath, a.prefs)
	}
	a.prefsMu.Unlock()
	return resolved, true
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
			runtime.Show(ctx)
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
	if a.openFileDialogFn == nil {
		a.openFileDialogFn = func(opts runtime.OpenDialogOptions) (string, error) {
			return runtime.OpenFileDialog(ctx, opts)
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
	if a.telemetry != nil {
		go a.telemetry.Run(loopCtx)
	}
	a.applySettings(a.settings())
	a.restoreWindowPosition()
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
	a.SaveWindowState()
	minimize := a.settings().MinimizeToTray
	a.mu.Lock()
	shouldHide := !a.quitting && minimize && a.trayActive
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

func (a *App) setReleaseLockFn(fn func()) {
	a.mu.Lock()
	a.releaseLockFn = fn
	a.mu.Unlock()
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
	a.SaveWindowState()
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
	releaseLock := a.releaseLockFn
	a.releaseLockFn = nil
	trayHandle := a.trayHandle
	a.trayHandle = nil
	a.trayActive = false
	a.mu.Unlock()
	if sigStop != nil {
		sigStop()
	}
	if a.telemetry != nil {
		offCtx, offCancel := context.WithTimeout(context.Background(), 2*time.Second)
		a.telemetry.ReportOffline(offCtx)
		offCancel()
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
	if releaseLock != nil {
		releaseLock()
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
		a.syncTelemetryAccount()
		a.emitState()
		return
	}
	a.mu.Lock()
	a.connected = true
	a.account = acct
	a.authError = ""
	a.lastLogout = nil
	a.mu.Unlock()
	a.sync.SetAuthenticated(true, acct.Name)
	a.syncTelemetryAccount()
	a.emitState()
}

// GetState returns the current application connection, identity, sync, and update status.
func (a *App) GetState() AppState {
	syncSt := a.sync.Status()
	settings := a.settings()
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

	var telSt telemetry.Status
	if a.telemetry != nil {
		telSt = a.telemetry.Status()
	}
	var logoutCopy *oauth.LogoutOutcome
	if a.lastLogout != nil {
		cp := *a.lastLogout
		logoutCopy = &cp
	}
	return AppState{
		Version:           version.Version,
		Origin:            a.cfg.Origin,
		Connected:         a.connected,
		AuthBusy:          a.authBusy,
		AuthError:         a.authError,
		LastLogout:        logoutCopy,
		Account:           acctCopy,
		GrantedScopes:     a.oauthMgr.GrantedScopes(),
		CharacterMismatch: mismatch,
		MinimizeToTray:    settings.MinimizeToTray && a.trayActive,
		Settings:          settings,
		CLIEnvOverride:    strings.TrimSpace(a.cfg.GhostCLI) != "",
		Sync:              syncSt,
		Telemetry:         telSt,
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
	return a.loginWithScopes("")
}

// loginWithScopes runs browser sign-in; an empty scope string uses the manager default scopes.
func (a *App) loginWithScopes(scopes string) (AppState, error) {
	a.mu.Lock()
	if a.authBusy {
		a.mu.Unlock()
		return a.GetState(), errors.New("login already in progress")
	}
	a.authBusy = true
	a.authError = ""
	a.lastLogout = nil
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 3*time.Minute)
	defer cancel()
	a.loginCancel = cancel
	a.mu.Unlock()
	a.emitState()

	var err error
	if scopes == "" {
		_, err = a.oauthMgr.Login(ctx)
	} else {
		_, err = a.oauthMgr.LoginWithScopes(ctx, scopes)
	}
	if err != nil {
		log.Printf("ERROR login: %v", err)
		a.mu.Lock()
		a.authBusy = false
		a.loginCancel = nil
		a.authError = err.Error()
		if errors.Is(err, context.Canceled) {
			a.authError = "Sign-in cancelled"
		}
		a.mu.Unlock()
		a.emitState()
		return a.GetState(), err
	}

	acct, err := a.api.GetAccountCharacter(ctx)
	if err != nil {
		log.Printf("ERROR login GetAccountCharacter: %v", err)
		a.mu.Lock()
		a.authBusy = false
		a.loginCancel = nil
		a.connected = false
		a.account = nil
		a.authError = "Login succeeded but failed to load character: " + err.Error()
		a.mu.Unlock()
		a.emitState()
		return a.GetState(), err
	}

	a.mu.Lock()
	a.authBusy = false
	a.loginCancel = nil
	a.connected = true
	a.account = acct
	a.authError = ""
	a.lastLogout = nil
	a.mu.Unlock()

	log.Print("INFO Reapers Arsenal sign-in succeeded")
	a.sync.SetAuthenticated(true, acct.Name)
	a.syncTelemetryAccount()
	a.emitState()
	return a.GetState(), nil
}

// CancelLogin aborts an in-flight browser sign-in so the user can retry immediately.
func (a *App) CancelLogin() AppState {
	a.mu.Lock()
	cancel := a.loginCancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return a.GetState()
}

// Logout revokes the OAuth grant and clears all secrets from the OS keychain.
func (a *App) Logout() (AppState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	outcome, err := a.oauthMgr.LogoutWithOutcome(ctx)
	if outcome.KeychainError != "" {
		log.Printf("WARN logout keychain removal: %s", outcome.KeychainError)
	}
	if outcome.RemoteError != "" {
		log.Printf("WARN logout remote revoke: %s", outcome.RemoteError)
	}

	a.mu.Lock()
	a.connected = false
	a.account = nil
	a.authBusy = false
	a.authError = ""
	logoutCopy := outcome
	a.lastLogout = &logoutCopy
	a.mu.Unlock()

	a.sync.SetAuthenticated(false, "")
	a.syncTelemetryAccount()
	a.emitState()
	return a.GetState(), err
}

// PairGhostProtocol triggers read-only (`observe`) pairing with the selected local character.
func (a *App) PairGhostProtocol(character string) (AppState, error) {
	if a.sync.Status().CircuitOpen {
		return a.GetState(), errors.New("GhostProtocol circuit breaker is open after repeated failures — click Re-arm to retry")
	}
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

// SetSyncPaused pauses or resumes background syncing and persists the choice across restarts.
func (a *App) SetSyncPaused(paused bool) AppState {
	a.prefsMu.Lock()
	a.prefs.SyncPaused = paused
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	a.sync.SetPaused(paused)
	a.emitState()
	return a.GetState()
}

// SyncNow triggers an immediate background check and sync pass.
func (a *App) SyncNow() AppState {
	if a.sync.Status().CircuitOpen {
		return a.GetState()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	a.sync.SyncOnce(ctx)
	a.emitState()
	return a.GetState()
}

// RearmSync resets the GhostProtocol/sync circuit breaker and triggers an immediate retry.
func (a *App) RearmSync() AppState {
	a.sync.Rearm()
	return a.GetState()
}

// CheckForUpdate immediately checks GitHub Releases for a newer version
// (debounced for 5 seconds inside the updater) and returns the updated AppState.
func (a *App) CheckForUpdate() AppState {
	if a.updater == nil {
		return a.GetState()
	}
	a.mu.Lock()
	baseCtx := a.ctx
	a.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()

	a.updater.CheckForUpdateNow(ctx)
	a.emitState()
	return a.GetState()
}

// ApplyUpdate downloads, SHA-256 verifies, installs, and relaunches a pending release
// after explicit user confirmation in the UI.
func (a *App) ApplyUpdate() (AppState, error) {
	if a.updater == nil {
		return a.GetState(), errors.New("updater is unavailable")
	}
	a.mu.Lock()
	baseCtx := a.ctx
	a.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 5*time.Minute)
	defer cancel()

	err := a.updater.ApplyUpdate(ctx)
	a.emitState()
	return a.GetState(), err
}

// OpenArsenal opens the configured Arsenal origin in the OS default browser.
func (a *App) OpenArsenal() error {
	origin, err := config.ValidateOrigin(a.cfg.Origin)
	if err != nil {
		return err
	}
	return a.openExternalURL(origin)
}

// OpenPrivacyNotice opens the configured Arsenal origin's /privacy notice in the OS default browser.
func (a *App) OpenPrivacyNotice() error {
	origin, err := config.ValidateOrigin(a.cfg.Origin)
	if err != nil {
		return err
	}
	return a.openExternalURL(origin + "/privacy")
}

// OpenAccountConnections opens the configured Arsenal origin's /account/connections page in the OS default browser.
func (a *App) OpenAccountConnections() error {
	origin, err := config.ValidateOrigin(a.cfg.Origin)
	if err != nil {
		return err
	}
	return a.openExternalURL(origin + "/account/connections")
}

// OpenUpdateRelease opens the GitHub Releases page for the pending update in the default browser.
func (a *App) OpenUpdateRelease() error {
	if a.updater == nil {
		return errors.New("updater is unavailable")
	}
	releaseURL := strings.TrimSpace(a.updater.Status().ReleaseURL)
	if releaseURL == "" {
		return errors.New("no release URL available")
	}
	return a.openExternalURL(releaseURL)
}

// OpenUpdateStore opens the Microsoft Store listing or updates page for MSIX-managed installs.
func (a *App) OpenUpdateStore() error {
	if a.updater == nil {
		return errors.New("updater is unavailable")
	}
	storeURL := strings.TrimSpace(a.updater.Status().StoreURL)
	if storeURL == "" {
		return errors.New("no Microsoft Store URL available")
	}
	return a.openExternalURL(storeURL)
}

func (a *App) openExternalURL(rawURL string) error {
	a.mu.Lock()
	openFn := a.openURLFn
	ctx := a.ctx
	a.mu.Unlock()
	if openFn != nil {
		return openFn(rawURL)
	}
	if ctx == nil {
		return errors.New("browser unavailable before application startup")
	}
	runtime.BrowserOpenURL(ctx, rawURL)
	return nil
}

// validateGhostCLIPath restricts the path the WebView may point the helper at: a regular file named
// ghostprotocol or ghostprotocol.exe, since the helper executes it (see docs/THREAT_MODEL.md).
func validateGhostCLIPath(path string, st os.FileInfo) error {
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", path)
	}
	switch strings.ToLower(filepath.Base(path)) {
	case "ghostprotocol", "ghostprotocol.exe":
		return nil
	}
	return fmt.Errorf("%q is not a GhostProtocol executable (expected ghostprotocol or ghostprotocol.exe)", filepath.Base(path))
}

// ChooseGhostCLI opens a native cross-platform file picker to select the GhostProtocol executable.
func (a *App) ChooseGhostCLI() (AppState, error) {
	a.mu.Lock()
	openFn := a.openFileDialogFn
	a.mu.Unlock()
	if openFn == nil {
		return a.GetState(), errors.New("file picker unavailable before application startup")
	}

	opts := runtime.OpenDialogOptions{
		Title:                      "Select GhostProtocol Executable",
		ShowHiddenFiles:            true,
		TreatPackagesAsDirectories: true,
	}
	if curPath := strings.TrimSpace(a.ghost.CLI().Path); curPath != "" {
		dir := filepath.Dir(curPath)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			opts.DefaultDirectory = dir
		}
	}
	if goruntime.GOOS == "windows" {
		opts.Filters = []runtime.FileFilter{
			{DisplayName: "Executables (*.exe)", Pattern: "*.exe"},
			{DisplayName: "All Files (*.*)", Pattern: "*.*"},
		}
	}

	selected, err := openFn(opts)
	if err != nil {
		return a.GetState(), err
	}
	if strings.TrimSpace(selected) == "" {
		return a.GetState(), nil
	}
	return a.SetGhostCLI(selected)
}

// SetGhostCLI validates and persists an explicit GhostProtocol executable path in local preferences.
func (a *App) SetGhostCLI(path string) (AppState, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return a.GetState(), errors.New("GhostProtocol executable path is required")
	}
	st, err := os.Stat(trimmed)
	if err != nil {
		return a.GetState(), fmt.Errorf("cannot access %q: %w", trimmed, err)
	}
	if err := validateGhostCLIPath(trimmed, st); err != nil {
		return a.GetState(), err
	}

	cli := ghost.ResolveCLI(trimmed, a.cfg.Server)

	a.prefsMu.Lock()
	prev := a.prefs
	a.prefs.GhostCLI = cli.Path
	saveErr := config.SavePreferences(a.prefsPath, a.prefs)
	if saveErr != nil {
		a.prefs = prev
	}
	a.prefsMu.Unlock()
	if saveErr != nil {
		return a.GetState(), fmt.Errorf("save preferences: %w", saveErr)
	}

	a.ghost.SetCLI(cli)
	a.sync.RefreshCLI(cli)
	a.emitState()
	return a.GetState(), nil
}

// ResetGhostCLI clears any saved GhostProtocol executable preference and re-runs auto-detection.
func (a *App) ResetGhostCLI() (AppState, error) {
	a.prefsMu.Lock()
	prev := a.prefs
	a.prefs.GhostCLI = ""
	a.prefs.DetectedGhostCLI = ""
	saveErr := config.SavePreferences(a.prefsPath, a.prefs)
	if saveErr != nil {
		a.prefs = prev
	}
	a.prefsMu.Unlock()
	if saveErr != nil {
		return a.GetState(), fmt.Errorf("save preferences: %w", saveErr)
	}

	var cli ghost.ResolvedCLI
	if strings.TrimSpace(a.cfg.GhostCLI) != "" {
		cli = ghost.ResolveCLI(a.cfg.GhostCLI, a.cfg.Server)
	} else {
		foundFromClient := false
		if det, ok := a.proc.(procwatch.ClientDetector); ok {
			if running, exePath := det.DetectClient(); running && exePath != "" {
				if resolved, ok := ghost.ResolveCLIFromClientExe(exePath, a.cfg.Server); ok {
					cli = resolved
					foundFromClient = true
					a.prefsMu.Lock()
					a.prefs.DetectedGhostCLI = cli.Path
					savePrefsBestEffort(a.prefsPath, a.prefs)
					a.prefsMu.Unlock()
				}
			}
		}
		if !foundFromClient {
			cli = ghost.ResolveCLI("", a.cfg.Server)
		}
	}

	a.ghost.SetCLI(cli)
	a.sync.RefreshCLI(cli)
	a.emitState()
	return a.GetState(), nil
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
	if st.CircuitOpen {
		return fitting.Inspection{}, errors.New("GhostProtocol circuit breaker is open after repeated failures — click Re-arm to retry")
	}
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
	showCtx, showCancel := context.WithTimeout(ctx, 5*time.Second)
	showInfo, showErr := a.ghost.GetShipShowInfo(showCtx, st.SelectedCharacter, snap.ShipState)
	showCancel()
	if showErr != nil {
		log.Printf("WARN inspect fit show_info unavailable: %v", showErr)
		showInfo = nil
	}
	return fitting.BuildFromSnapshotWithShowInfo(snap, showInfo, input.Name, input.Notes), nil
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
