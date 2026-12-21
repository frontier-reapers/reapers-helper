package syncer

import (
	"fmt"
	"time"

	"github.com/frontier-reapers/go-ghostprotocol/procwatch"
)

// DefaultSurveyTimeoutThreshold is how long a GhostProtocol survey pipe_error (reason: timeout)
// incident must persist without recovery before a single redacted summary is staged for triage.
const DefaultSurveyTimeoutThreshold = 15 * time.Minute

// Timer represents a cancellable one-shot timer (satisfied by *time.Timer).
type Timer interface {
	Stop() bool
}

type surveyTimeoutIncident struct {
	active    bool
	staged    bool
	gen       uint64
	startedAt time.Time
	attempts  int
	timer     Timer
}

func (s *Syncer) syncExpectedLocked() bool {
	return s.authenticated &&
		!s.status.Paused &&
		s.status.ClientRunning &&
		s.status.SelectedCharacter != "" &&
		s.status.SelectedPaired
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

// recordSurveyPipeTimeout starts or updates the in-memory GhostProtocol survey timeout incident
// and arms a single one-shot timer for the 15-minute threshold.
func (s *Syncer) recordSurveyPipeTimeout() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if !s.surveyTimeout.active {
		s.surveyTimeout.active = true
		s.surveyTimeout.staged = false
		s.surveyTimeout.gen++
		s.surveyTimeout.startedAt = now
		s.surveyTimeout.attempts = 1
		gen := s.surveyTimeout.gen
		s.surveyTimeout.timer = s.afterFunc(s.surveyTimeoutThreshold, func() {
			s.onSurveyTimeoutTimer(gen)
		})
		return
	}
	s.surveyTimeout.attempts++
}

// clearSurveyTimeoutIncident discards any active survey timeout incident on recovery or shutdown.
func (s *Syncer) clearSurveyTimeoutIncident() {
	s.mu.Lock()
	s.resetSurveyTimeoutLocked()
	s.mu.Unlock()
}

func (s *Syncer) resetSurveyTimeoutLocked() {
	if s.surveyTimeout.timer != nil {
		s.surveyTimeout.timer.Stop()
		s.surveyTimeout.timer = nil
	}
	if s.surveyTimeout.active {
		s.surveyTimeout.active = false
		s.surveyTimeout.staged = false
		s.surveyTimeout.startedAt = time.Time{}
		s.surveyTimeout.attempts = 0
		s.surveyTimeout.gen++
	}
}

// maybeStageSurveyTimeout stages the incident summary if an active incident has already
// reached the 15-minute threshold while sync is still expected.
func (s *Syncer) maybeStageSurveyTimeout() {
	s.mu.Lock()
	if !s.surveyTimeout.active || s.surveyTimeout.staged {
		s.mu.Unlock()
		return
	}
	if !s.syncExpectedLocked() {
		s.resetSurveyTimeoutLocked()
		s.mu.Unlock()
		return
	}
	elapsed := s.now().Sub(s.surveyTimeout.startedAt)
	if elapsed < s.surveyTimeoutThreshold {
		s.mu.Unlock()
		return
	}
	summary, detail := s.markSurveyTimeoutStagedLocked(elapsed)
	s.mu.Unlock()

	s.reportCollectionError("location", "survey_sync_failed", summary, detail)
}

func (s *Syncer) onSurveyTimeoutTimer(gen uint64) {
	s.mu.Lock()
	if !s.surveyTimeout.active || s.surveyTimeout.gen != gen || s.surveyTimeout.staged {
		s.mu.Unlock()
		return
	}
	if !s.syncExpectedLocked() {
		s.resetSurveyTimeoutLocked()
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	// Verify the game client is still running even if the sync breaker is open and skipped step().
	if !s.isClientRunning() {
		s.mu.Lock()
		if s.surveyTimeout.active && s.surveyTimeout.gen == gen {
			s.resetSurveyTimeoutLocked()
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	if !s.surveyTimeout.active || s.surveyTimeout.gen != gen || s.surveyTimeout.staged {
		s.mu.Unlock()
		return
	}
	if !s.syncExpectedLocked() {
		s.resetSurveyTimeoutLocked()
		s.mu.Unlock()
		return
	}
	elapsed := s.now().Sub(s.surveyTimeout.startedAt)
	if elapsed < s.surveyTimeoutThreshold {
		remaining := s.surveyTimeoutThreshold - elapsed
		s.surveyTimeout.timer = s.afterFunc(remaining, func() {
			s.onSurveyTimeoutTimer(gen)
		})
		s.mu.Unlock()
		return
	}
	summary, detail := s.markSurveyTimeoutStagedLocked(elapsed)
	s.mu.Unlock()

	s.reportCollectionError("location", "survey_sync_failed", summary, detail)
}

func (s *Syncer) markSurveyTimeoutStagedLocked(elapsed time.Duration) (string, map[string]any) {
	if s.surveyTimeout.timer != nil {
		s.surveyTimeout.timer.Stop()
		s.surveyTimeout.timer = nil
	}
	s.surveyTimeout.staged = true
	attempts := s.surveyTimeout.attempts
	breakerOpen := s.status.CircuitOpen
	elapsedRounded := elapsed.Truncate(time.Second)

	summary := fmt.Sprintf(
		"GhostProtocol survey pipe_error (timeout) persisted for %s (%d failed attempts, sync breaker open=%t)",
		elapsedRounded,
		attempts,
		breakerOpen,
	)
	detail := map[string]any{
		"failure_class":     "pipe_error:timeout",
		"elapsed_seconds":   int(elapsed / time.Second),
		"failed_attempts":   attempts,
		"sync_breaker_open": breakerOpen,
	}
	return summary, detail
}
