package syncer

import (
	"fmt"
	"time"

	"github.com/frontier-reapers/go-ghostprotocol/procwatch"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

// DefaultSurveyTimeoutThreshold is how long a GhostProtocol pipe_error (reason: timeout)
// incident must persist without recovery before a single redacted summary is staged for triage.
const DefaultSurveyTimeoutThreshold = telemetry.DefaultPipeTimeoutThreshold

// Timer represents a cancellable one-shot timer (satisfied by *time.Timer).
type Timer = telemetry.Timer

func (s *Syncer) syncExpected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authenticated &&
		!s.status.Paused &&
		s.status.ClientRunning &&
		s.status.SelectedCharacter != "" &&
		s.status.SelectedPaired
}

func (s *Syncer) isCircuitOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.CircuitOpen
}

func (s *Syncer) isClientRunning() bool {
	if s.proc == nil {
		return false
	}
	if det, ok := s.proc.(procwatch.ClientDetector); ok {
		running, _ := det.DetectClient()
		return running
	}
	return s.proc.IsClientRunning()
}

func (s *Syncer) newPipeTimeoutGate(category, errorCode, label string) *telemetry.PipeTimeoutGate {
	return telemetry.NewPipeTimeoutGate(telemetry.PipeTimeoutGateOptions{
		Threshold: s.surveyTimeoutThreshold,
		Now:       s.now,
		AfterFunc: s.afterFunc,
		StillExpected: func() bool {
			return s.syncExpected() && s.isClientRunning()
		},
		OnStage: func(elapsed time.Duration, attempts int) {
			breakerOpen := s.isCircuitOpen()
			summary := fmt.Sprintf(
				"GhostProtocol %s pipe_error (timeout) persisted for %s (%d failed attempts, sync breaker open=%t)",
				label,
				elapsed.Truncate(time.Second),
				attempts,
				breakerOpen,
			)
			detail := map[string]any{
				"failure_class":     "pipe_error:timeout",
				"elapsed_seconds":   int(elapsed / time.Second),
				"failed_attempts":   attempts,
				"sync_breaker_open": breakerOpen,
			}
			s.reportCollectionError(category, errorCode, summary, detail)
		},
	})
}

func (s *Syncer) clearAllPipeTimeouts() {
	s.surveyTimeout.Clear()
	s.killmailTimeout.Clear()
	s.miningTimeout.Clear()
}

func (s *Syncer) maybeStagePipeTimeouts() {
	s.surveyTimeout.MaybeStage()
	s.killmailTimeout.MaybeStage()
	s.miningTimeout.MaybeStage()
}
