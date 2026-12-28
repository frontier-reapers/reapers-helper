package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/applog"
	"github.com/frontier-reapers/reapers-helper/internal/intel"
)

const maxClientLogBytes = 2000

// GetSitrepSuggestion returns SITREP form pre-fill data built from the player's
// nearby objects and visible structures. GhostProtocol is read at most once a
// minute; the observed time is refreshed on every call.
func (a *App) GetSitrepSuggestion() intel.Suggestion {
	now := time.Now().UTC()
	unavailable := func(reason string) intel.Suggestion {
		return intel.Suggestion{ObservedAtISO: now.Format("2006-01-02T15:04"), Reason: reason}
	}
	st := a.sync.Status()
	switch {
	case a.prefill == nil:
		return unavailable("GhostProtocol is not available")
	case st.CircuitOpen:
		return unavailable("GhostProtocol circuit breaker is open — click Re-arm to retry")
	case !st.ClientRunning || st.SelectedCharacter == "" || !st.SelectedPaired:
		return unavailable("Pair GhostProtocol with a running EVE Frontier character to pre-fill SITREPs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return a.prefill.Suggest(ctx, st.SelectedCharacter, st.CurrentSystemName)
}

// GetLogs returns the tail of the Reapers Helper log file (both raw and redacted)
// for the Show Logs dialog.
func (a *App) GetLogs() (applog.View, error) {
	view, err := applog.Tail(applog.DefaultPath(), applog.DefaultTailLines, applog.DefaultTailBytes)
	if err != nil {
		log.Printf("ERROR read log file: %v", err)
		return view, err
	}
	a.refreshRedactorNames()
	if !view.Missing && a.errorReporter != nil {
		view.RedactedText = a.errorReporter.Redactor().ScrubText(view.Text)
	}
	return view, nil
}

// OpenLogFolder reveals the log file's folder in the OS file manager.
func (a *App) OpenLogFolder() error {
	if err := applog.RevealFolder(applog.DefaultPath()); err != nil {
		log.Printf("ERROR open log folder: %v", err)
		return err
	}
	return nil
}

// LogClientError records a failure observed in the WebView UI in the log file.
func (a *App) LogClientError(message string) error {
	msg := strings.TrimSpace(message)
	if msg == "" {
		return errors.New("empty message")
	}
	if len(msg) > maxClientLogBytes {
		msg = msg[:maxClientLogBytes] + "…"
	}
	log.Printf("ERROR ui: %s", strings.ReplaceAll(msg, "\n", " | "))
	return nil
}
