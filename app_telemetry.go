package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/oauth"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

type ghostShipsAdapter struct {
	client *ghost.Client
}

func (g ghostShipsAdapter) ListVisibleShips(ctx context.Context, character string) ([]ghost.VisibleShip, error) {
	if g.client == nil {
		return nil, nil
	}
	return ghost.ListVisibleShips(ctx, g.client, character)
}

func (a *App) refreshRedactorNames() {
	if a.errorReporter == nil {
		return
	}
	var names []string
	a.mu.Lock()
	if a.account != nil && a.account.Name != "" {
		names = append(names, a.account.Name)
	}
	a.mu.Unlock()
	if a.sync != nil {
		st := a.sync.Status()
		if st.SelectedCharacter != "" {
			names = append(names, st.SelectedCharacter)
		}
		for _, gc := range st.GameClients {
			if gc.CharacterName != "" {
				names = append(names, gc.CharacterName)
			}
		}
	}
	a.errorReporter.Redactor().SetKnownNames(names)
}

func (a *App) telemetrySnapshot() telemetry.LocalSnapshot {
	if a.sync == nil {
		return telemetry.LocalSnapshot{}
	}
	st := a.sync.Status()
	a.mu.Lock()
	mismatch := a.account != nil && st.SelectedCharacter != "" &&
		!strings.EqualFold(a.account.Name, st.SelectedCharacter)
	a.mu.Unlock()
	return telemetry.LocalSnapshot{
		ClientRunning:     st.ClientRunning,
		SameLocationCLI:   st.ClientSameLocation,
		SelectedCharacter: st.SelectedCharacter,
		SelectedPaired:    st.SelectedPaired,
		CurrentSystemID:   st.CurrentSystemID,
		CurrentSystemName: st.CurrentSystemName,
		CharacterMismatch: mismatch,
	}
}

func hasCurrentTelemetryConsent(acct *arsenal.AccountCharacter) bool {
	return acct != nil &&
		acct.TelemetryConsentAt != nil &&
		acct.TelemetryConsentVersion == telemetry.ConsentVersion
}

// revalidateTelemetryAccount clears no local state and sends no location. Only
// a fresh server response for the same account can authorize a presence retry.
func (a *App) revalidateTelemetryAccount(ctx context.Context) bool {
	a.mu.Lock()
	account, connected := a.account, a.connected
	a.mu.Unlock()
	if !connected || account == nil || account.CharacterID == "" || a.api == nil {
		return false
	}
	fresh, err := a.api.GetAccountCharacter(ctx)
	if err != nil || fresh.CharacterID != account.CharacterID || !fresh.TelemetryEligible || !hasCurrentTelemetryConsent(fresh) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connected && a.account == account
}

func (a *App) syncTelemetryAccount() {
	a.mu.Lock()
	connected := a.connected
	eligible := a.account != nil && a.account.TelemetryEligible
	consented := hasCurrentTelemetryConsent(a.account)
	a.mu.Unlock()
	if a.errorReporter != nil {
		a.errorReporter.SetAuthenticated(connected)
	}
	a.refreshRedactorNames()
	if a.telemetry != nil {
		a.telemetry.SetAccount(connected, eligible, consented)
	}
}

func parsePauseDuration(raw string) (time.Duration, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1h", "hour":
		return time.Hour, nil
	case "1d", "day":
		return 24 * time.Hour, nil
	case "1w", "week":
		return 7 * 24 * time.Hour, nil
	case "indefinite", "forever", "":
		return 0, nil
	default:
		return 0, fmt.Errorf("unsupported pause duration %q", raw)
	}
}

// PauseTelemetryStatus pauses status/location reporting for 1h, 1d, 1w, or indefinitely.
func (a *App) PauseTelemetryStatus(duration string) (AppState, error) {
	d, err := parsePauseDuration(duration)
	if err != nil {
		return a.GetState(), err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	paused, pausedUntil := a.telemetry.Pause(ctx, d)
	a.prefsMu.Lock()
	a.prefs.TelemetryPaused = paused
	a.prefs.TelemetryPausedUntil = pausedUntil
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	a.emitState()
	return a.GetState(), nil
}

// ResumeTelemetryStatus resumes status/location reporting immediately.
func (a *App) ResumeTelemetryStatus() AppState {
	a.prefsMu.Lock()
	a.prefs.TelemetryPaused = false
	a.prefs.TelemetryPausedUntil = ""
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a.telemetry.Resume(ctx)
	a.emitState()
	return a.GetState()
}

// DismissTelemetryWarning dismisses the 7-day yellow location warning banner.
func (a *App) DismissTelemetryWarning() AppState {
	dismissedAt := a.telemetry.DismissWarning()
	a.prefsMu.Lock()
	a.prefs.TelemetryWarningDismissedAt = dismissedAt
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	a.emitState()
	return a.GetState()
}

// AcceptTelemetryUpgrade upgrades OAuth scopes and records explicit telemetry consent.
func (a *App) AcceptTelemetryUpgrade() (AppState, error) {
	a.prefsMu.Lock()
	a.prefs.TelemetryUpgradeDismissed = false
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	if a.telemetry != nil {
		a.telemetry.ResetUpgradeDismissed()
	}

	if !a.oauthMgr.HasAllScopes(oauth.TelemetryScopes...) {
		if _, err := a.loginWithScopes(oauth.UpgradedScopes()); err != nil {
			return a.GetState(), err
		}
		if !a.oauthMgr.HasAllScopes(oauth.TelemetryScopes...) {
			// The user narrowed the grant on the consent screen: never record consent without both scopes.
			return a.GetState(), errors.New("telemetry permissions were not granted")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.api.RecordTelemetryConsent(ctx, telemetry.ConsentVersion); err != nil {
		log.Printf("ERROR record telemetry consent: %v", err)
		return a.GetState(), err
	}
	if acct, err := a.api.GetAccountCharacter(ctx); err == nil {
		a.mu.Lock()
		a.account = acct
		a.connected = true
		a.mu.Unlock()
		a.syncTelemetryAccount()
	}
	a.emitState()
	return a.GetState(), nil
}

// DismissTelemetryUpgrade dismisses the scope-upgrade opt-in modal.
func (a *App) DismissTelemetryUpgrade() AppState {
	a.prefsMu.Lock()
	a.prefs.TelemetryUpgradeDismissed = true
	savePrefsBestEffort(a.prefsPath, a.prefs)
	a.prefsMu.Unlock()
	a.telemetry.DismissUpgradeModal()
	a.emitState()
	return a.GetState()
}

// RearmTelemetry resets the isolated presence/proximity circuit breaker.
func (a *App) RearmTelemetry() AppState {
	if a.telemetry != nil {
		a.telemetry.Rearm()
	}
	a.emitState()
	return a.GetState()
}

// RearmErrorReporting resets the isolated collection-error reporting circuit breaker.
func (a *App) RearmErrorReporting() AppState {
	if a.errorReporter != nil {
		a.errorReporter.Rearm()
	}
	a.emitState()
	return a.GetState()
}

// SendPendingErrorReport uploads a user-approved staged collection error report.
func (a *App) SendPendingErrorReport(id string) (AppState, error) {
	if a.errorReporter == nil {
		return a.GetState(), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := a.errorReporter.SendPending(ctx, id)
	a.emitState()
	return a.GetState(), err
}

// IgnorePendingErrorReport dismisses a staged collection error report and suppresses duplicates for 1 hour.
func (a *App) IgnorePendingErrorReport(id string) AppState {
	if a.errorReporter != nil {
		a.errorReporter.IgnorePending(id)
	}
	a.emitState()
	return a.GetState()
}

// SendAllPendingErrorReports uploads staged collection error reports sequentially up to the hourly cap.
func (a *App) SendAllPendingErrorReports() (AppState, error) {
	if a.errorReporter == nil {
		return a.GetState(), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	_, err := a.errorReporter.SendAllPending(ctx)
	a.emitState()
	return a.GetState(), err
}

// IgnoreAllPendingErrorReports dismisses all staged collection error reports for 1 hour.
func (a *App) IgnoreAllPendingErrorReports() AppState {
	if a.errorReporter != nil {
		a.errorReporter.IgnoreAllPending()
	}
	a.emitState()
	return a.GetState()
}
