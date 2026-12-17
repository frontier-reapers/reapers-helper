package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/config"
	"github.com/frontier-reapers/reapers-helper/internal/fitting"
	"github.com/frontier-reapers/reapers-helper/internal/fitwatch"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/version"
)

const fitWatchTickInterval = 30 * time.Second

// SettingsView is returned to the Settings window.
type SettingsView struct {
	Settings config.Settings `json:"settings"`
	Defaults config.Settings `json:"defaults"`
	Path     string          `json:"path"`
}

// settings returns the effective user settings.
func (a *App) settings() config.Settings {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	return a.prefs.EffectiveSettings(a.cfg)
}

// GetSettings returns the current settings, the defaults and where they are stored.
func (a *App) GetSettings() SettingsView {
	return SettingsView{Settings: a.settings(), Defaults: config.DefaultSettings(a.cfg), Path: a.prefsPath}
}

// SaveSettings validates, persists and applies new settings.
func (a *App) SaveSettings(s config.Settings) (AppState, error) {
	if err := s.Validate(); err != nil {
		return a.GetState(), err
	}
	return a.storeSettings(s)
}

// ResetSettings restores the default settings.
func (a *App) ResetSettings() (AppState, error) {
	return a.storeSettings(config.DefaultSettings(a.cfg))
}

func (a *App) storeSettings(s config.Settings) (AppState, error) {
	a.prefsMu.Lock()
	prev := a.prefs
	next := s
	a.prefs.Settings = &next
	err := config.SavePreferences(a.prefsPath, a.prefs)
	if err != nil {
		a.prefs = prev
	}
	a.prefsMu.Unlock()
	if err != nil {
		log.Printf("ERROR save settings %q: %v", a.prefsPath, err)
		return a.GetState(), fmt.Errorf("save settings: %w", err)
	}
	a.applySettings(s)
	a.emitState()
	return a.GetState(), nil
}

// applySettings pushes settings into the running components.
func (a *App) applySettings(s config.Settings) {
	a.sync.SetPollInterval(s.SyncInterval())
	if a.prefill != nil {
		a.prefill.SetMinInterval(s.SitrepRefreshInterval())
	}
	if !s.FitPromptEnabled {
		a.resetFitState()
	}
}

// runFitWatch periodically compares the current fit with Reapers Arsenal. The
// ticker is cheap (no I/O); the real check only runs once per configured interval.
func (a *App) runFitWatch(ctx context.Context) {
	ticker := time.NewTicker(fitWatchTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.fitWatchTick(ctx)
		}
	}
}

func (a *App) fitWatchEligible(set config.Settings) (character string, ok bool) {
	st := a.sync.Status()
	a.mu.Lock()
	connected := a.connected
	a.mu.Unlock()
	ok = a.fitwatch != nil && set.FitPromptEnabled && connected &&
		a.oauthMgr.HasScope("fittings:read") && a.oauthMgr.HasScope("fittings:write") &&
		st.ClientRunning && st.SelectedPaired && st.SelectedCharacter != "" && !st.CircuitOpen && !st.Paused
	return st.SelectedCharacter, ok
}

func (a *App) fitWatchTick(ctx context.Context) {
	set := a.settings()
	character, ok := a.fitWatchEligible(set)
	if !ok {
		a.resetFitState()
		return
	}
	a.mu.Lock()
	due := a.lastFitCheck.IsZero() || time.Since(a.lastFitCheck) >= set.FitCheckInterval()
	if due {
		a.lastFitCheck = time.Now()
	}
	a.mu.Unlock()
	if due {
		a.runFitCheck(ctx, character)
	}
}

func (a *App) runFitCheck(ctx context.Context, character string) {
	checkCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	prompt, err := a.fitwatch.Check(checkCtx, character, a.isFitDismissed)
	if err != nil {
		log.Printf("ERROR fit prompt check: %v", err)
		return
	}
	a.setFitPrompt(prompt)
}

func (a *App) isFitDismissed(fingerprint string) bool {
	a.prefsMu.Lock()
	defer a.prefsMu.Unlock()
	return a.prefs.IsFitDismissed(fingerprint)
}

func (a *App) setFitPrompt(p *fitwatch.Prompt) {
	a.mu.Lock()
	changed := (a.fitPrompt == nil) != (p == nil) ||
		(p != nil && a.fitPrompt != nil && (p.Fingerprint != a.fitPrompt.Fingerprint || p.Kind != a.fitPrompt.Kind))
	a.fitPrompt = p
	a.mu.Unlock()
	if changed {
		a.emitState()
	}
}

// resetFitState clears the prompt and makes the next eligible tick check immediately.
func (a *App) resetFitState() {
	a.mu.Lock()
	a.lastFitCheck = time.Time{}
	a.mu.Unlock()
	a.setFitPrompt(nil)
}

func (a *App) currentFitPrompt() *fitwatch.Prompt {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fitPrompt == nil {
		return nil
	}
	cp := *a.fitPrompt
	return &cp
}

// SubmitPromptedFit submits the current fit in response to the fit prompt.
func (a *App) SubmitPromptedFit() (*arsenal.SavedFittingSummary, error) {
	saved, err := a.SubmitCurrentFit(FitSubmitInput{})
	if err != nil {
		return nil, err
	}
	a.setFitPrompt(nil)
	return saved, nil
}

// DismissFitPrompt hides the prompt. forever additionally remembers a fit so it is never offered again.
func (a *App) DismissFitPrompt(forever bool) AppState {
	prompt := a.currentFitPrompt()
	if prompt == nil {
		return a.GetState()
	}
	a.fitwatch.Decline(prompt.Fingerprint)
	if forever && prompt.Kind == fitwatch.KindSubmit {
		a.prefsMu.Lock()
		prev := a.prefs
		a.prefs.DismissFit(prompt.Fingerprint)
		if err := config.SavePreferences(a.prefsPath, a.prefs); err != nil {
			log.Printf("ERROR save dismissed fit %q: %v", a.prefsPath, err)
			a.prefs = prev
		}
		a.prefsMu.Unlock()
	}
	a.setFitPrompt(nil)
	return a.GetState()
}

// ReportUnsupportedFit opens a prefilled GitHub issue for an unsupported hull/assembly.
func (a *App) ReportUnsupportedFit() error {
	prompt := a.currentFitPrompt()
	if prompt == nil || prompt.Kind != fitwatch.KindUnsupported {
		return errors.New("no unsupported hull/assembly to report")
	}
	link := fitwatch.IssueURL(*prompt, version.Version)
	open := a.openURLFn
	if open == nil {
		open = func(raw string) error { return oauth.OpenSystemBrowser(context.Background(), raw) }
	}
	if err := open(link); err != nil {
		log.Printf("ERROR open unsupported-hull report: %v", err)
		return fmt.Errorf("could not open the browser: %w (copy this link instead: %s)", err, strings.TrimSpace(link))
	}
	return nil
}

// markFitSubmitted records a successfully submitted fit so it is not prompted again.
func (a *App) markFitSubmitted(insp fitting.Inspection) {
	if a.fitwatch == nil || insp.Payload == nil {
		return
	}
	a.fitwatch.MarkKnown(fitting.Fingerprint(fitting.ContentFromPayload(insp.Payload)))
}

func (a *App) fitPromptCopyLocked() *fitwatch.Prompt {
	if a.fitPrompt == nil {
		return nil
	}
	cp := *a.fitPrompt
	return &cp
}
