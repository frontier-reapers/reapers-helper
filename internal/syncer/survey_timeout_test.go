package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

type fakeTimer struct {
	clock   *fakeClock
	dueAt   time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, fn func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{
		clock: c,
		dueAt: c.now.Add(d),
		fn:    fn,
	}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	for {
		var next *fakeTimer
		for _, t := range c.timers {
			if t.stopped || t.fired || t.dueAt.After(target) {
				continue
			}
			if next == nil || t.dueAt.Before(next.dueAt) {
				next = t
			}
		}
		if next == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		c.now = next.dueAt
		next.fired = true
		fn := next.fn
		c.mu.Unlock()
		fn()
		c.mu.Lock()
	}
}

func (c *fakeClock) ActiveTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			count++
		}
	}
	return count
}

type fakeErrorSink struct {
	mu    sync.Mutex
	calls int
}

func (s *fakeErrorSink) ReportCollectionError(_ context.Context, _ arsenal.CollectionErrorRequest) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil
}

func (s *fakeErrorSink) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type fakePresenceTarget struct{}

func (fakePresenceTarget) ReportPresence(context.Context, arsenal.PresenceReportRequest) (*arsenal.PresenceReportResponse, error) {
	return &arsenal.PresenceReportResponse{}, nil
}

func (fakePresenceTarget) RecordTelemetryConsent(context.Context, string) error {
	return nil
}

func syntheticPipeTimeoutErr() error {
	return &ghost.ProtocolError{
		Code:   "pipe_error",
		Reason: "timeout",
		Err:    errors.New(`ghostprotocol [--character Reaper One --program reapers-helper call-json] failed: {"error":"pipe_error","reason":"timeout","pid":4242,"system":"30000001"}`),
	}
}

func newSurveyTimeoutHarness(maxFailures int) (*Syncer, *fakeProc, *fakeGhost, *fakeArsenal, *fakeClock, *telemetry.ErrorReporter, *fakeErrorSink) {
	clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	proc := &fakeProc{running: true}
	infest := 2
	planets := 4
	gh := &fakeGhost{
		clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
		known: &ghost.KnownSystemsResult{
			Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001", Region: "RegA"},
		},
		smap: &ghost.SystemMapData{SolarSystemID: "30000001", InfestationIndex: &infest},
		info: &ghost.SystemMapInfo{SpectralClass: "K", PlanetCount: &planets},
	}
	ar := &fakeArsenal{
		systems: []arsenal.GraphSystem{{ID: "rec-1", SolarSystemID: "30000001", Name: "SYS|001"}},
	}
	sink := &fakeErrorSink{}
	reporter := telemetry.NewErrorReporter(telemetry.ErrorReporterOptions{
		Sink:          sink,
		Redactor:      telemetry.NewRedactor("Reaper One"),
		Scopes:        fakeScopes{"telemetry:write": true},
		HelperVersion: "1.2.3",
		Platform:      "linux",
		Now:           clk.Now,
	})
	reporter.SetAuthenticated(true)

	s := New(Options{
		ProcChecker:            proc,
		Ghost:                  gh,
		Arsenal:                ar,
		Scopes:                 fakeScopes{"map:read": true, "map:write": true},
		MaxConsecutiveFailures: maxFailures,
		PollInterval:           30 * time.Second,
		ClientCheckInterval:    10 * time.Second,
		Now:                    clk.Now,
		AfterFunc:              clk.AfterFunc,
		OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
			reporter.Report(telemetry.ErrorReport{
				Category:  category,
				ErrorCode: errorCode,
				Summary:   summary,
				Detail:    detail,
			})
		},
	})
	s.SetAuthenticated(true, "Reaper One")
	return s, proc, gh, ar, clk, reporter, sink
}

func TestSurveyPipeTimeoutSingleFailureThenRecoveryDoesNotStage(t *testing.T) {
	s, _, gh, _, clk, reporter, sink := newSurveyTimeoutHarness(5)
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()

	st := s.SyncOnce(context.Background())
	if st.ConsecutiveFailures != 1 || st.LastError == "" {
		t.Fatalf("expected normal local failure tracking, got %+v", st)
	}
	if pending := reporter.Pending(); len(pending) != 0 {
		t.Fatalf("expected 0 staged reports after first timeout, got %+v", pending)
	}
	if clk.ActiveTimers() != 1 {
		t.Fatalf("expected 1 armed timeout timer, got %d", clk.ActiveTimers())
	}

	// Recover before 15 minutes.
	clk.Advance(5 * time.Minute)
	gh.mapErr = nil
	gh.infoErr = nil
	st = s.SyncOnce(context.Background())
	if st.ConsecutiveFailures != 0 || st.LastError != "" {
		t.Fatalf("expected clean recovery, got %+v", st)
	}
	if clk.ActiveTimers() != 0 {
		t.Fatalf("expected incident timer cancelled on recovery, got %d active", clk.ActiveTimers())
	}

	// Advancing well past 15 minutes must not stage or upload anything.
	clk.Advance(20 * time.Minute)
	if pending := reporter.Pending(); len(pending) != 0 {
		t.Fatalf("expected 0 staged reports after recovery, got %+v", pending)
	}
	if sink.Calls() != 0 {
		t.Fatalf("expected 0 uploads without confirmation, got %d", sink.Calls())
	}
}

func TestSurveyPipeTimeout15MinuteBoundaryWithRetriesNoDuplicatesAndRedacted(t *testing.T) {
	s, _, gh, _, clk, reporter, sink := newSurveyTimeoutHarness(10)
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()

	s.SyncOnce(context.Background())
	clk.Advance(14*time.Minute + 59*time.Second)
	s.SyncOnce(context.Background())
	if pending := reporter.Pending(); len(pending) != 0 {
		t.Fatalf("expected 0 staged reports before 15m boundary, got %+v", pending)
	}

	// Cross 15-minute threshold.
	clk.Advance(1 * time.Second)
	pending := reporter.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected exactly 1 staged report at 15m boundary, got %d (%+v)", len(pending), pending)
	}
	if sink.Calls() != 0 {
		t.Fatalf("expected 0 automatic uploads without user confirmation, got %d", sink.Calls())
	}

	rep := pending[0]
	if rep.Category != "location" || rep.ErrorCode != "survey_sync_failed" {
		t.Fatalf("unexpected report category/code: %+v", rep)
	}
	if rep.Detail["failure_class"] != "pipe_error:timeout" {
		t.Fatalf("expected normalized failure_class pipe_error:timeout, got %#v", rep.Detail)
	}
	if rep.Detail["elapsed_seconds"] != 900 {
		t.Fatalf("expected elapsed_seconds=900, got %#v", rep.Detail["elapsed_seconds"])
	}
	if rep.Detail["failed_attempts"] != 2 {
		t.Fatalf("expected failed_attempts=2, got %#v", rep.Detail["failed_attempts"])
	}
	if rep.Detail["sync_breaker_open"] != false {
		t.Fatalf("expected sync_breaker_open=false, got %#v", rep.Detail["sync_breaker_open"])
	}

	// Ensure no raw CLI output, PIDs, system/character identifiers, or command arguments leak.
	encoded, _ := json.Marshal(rep)
	body := string(encoded)
	for _, forbidden := range []string{
		"SYS|001", "30000001", "Reaper One", "4242", "--character", "--program", "call-json",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("staged report leaked forbidden token %q: %s", forbidden, body)
		}
	}

	// Additional failures in the same incident must not duplicate or increment pending count.
	clk.Advance(2 * time.Minute)
	s.SyncOnce(context.Background())
	pending = reporter.Pending()
	if len(pending) != 1 || pending[0].Count != 1 {
		t.Fatalf("expected no duplicate staging after threshold, got %+v", pending)
	}
	if sink.Calls() != 0 {
		t.Fatalf("expected 0 uploads without confirmation, got %d", sink.Calls())
	}
}

func TestSurveyPipeTimeoutStagesAt15MinutesEvenWhenSyncBreakerIsOpen(t *testing.T) {
	s, _, gh, _, clk, reporter, sink := newSurveyTimeoutHarness(2)
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()

	s.SyncOnce(context.Background())
	clk.Advance(1 * time.Minute)
	st := s.SyncOnce(context.Background())
	if !st.CircuitOpen || st.NextRetryAt != "" {
		t.Fatalf("expected sync breaker open with no pending retry, got %+v", st)
	}

	mapCallsAtTrip := gh.mapCalls["30000001"]
	infoCallsAtTrip := gh.infoCalls["30000001"]

	// Just before 15m: nothing staged, no extra survey calls.
	clk.Advance(13*time.Minute + 59*time.Second)
	if pending := reporter.Pending(); len(pending) != 0 {
		t.Fatalf("expected 0 staged reports before 15m, got %+v", pending)
	}

	// At 15m: stages once even though breaker is open and no retries occur.
	clk.Advance(1 * time.Second)
	pending := reporter.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected 1 staged report when breaker is open at 15m, got %d", len(pending))
	}
	if pending[0].Detail["sync_breaker_open"] != true {
		t.Fatalf("expected sync_breaker_open=true, got %#v", pending[0].Detail)
	}
	if pending[0].Detail["failed_attempts"] != 2 {
		t.Fatalf("expected failed_attempts=2, got %#v", pending[0].Detail)
	}
	if gh.mapCalls["30000001"] != mapCallsAtTrip || gh.infoCalls["30000001"] != infoCallsAtTrip {
		t.Fatalf("expected no extra survey calls after breaker opened: map %d->%d info %d->%d",
			mapCallsAtTrip, gh.mapCalls["30000001"], infoCallsAtTrip, gh.infoCalls["30000001"])
	}
	if sink.Calls() != 0 {
		t.Fatalf("expected 0 uploads without confirmation, got %d", sink.Calls())
	}
}

func TestSurveyPipeTimeoutResetsOnPauseGameCloseSessionEndAndShutdown(t *testing.T) {
	t.Run("pause sync cancels incident", func(t *testing.T) {
		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = syntheticPipeTimeoutErr()
		gh.infoErr = syntheticPipeTimeoutErr()

		s.SyncOnce(context.Background())
		s.SetPaused(true)
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on SetPaused(true), got %d", clk.ActiveTimers())
		}
		clk.Advance(20 * time.Minute)
		if len(reporter.Pending()) != 0 {
			t.Fatalf("expected no staged report after sync pause")
		}
	})

	t.Run("game close while breaker closed cancels incident", func(t *testing.T) {
		s, proc, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = syntheticPipeTimeoutErr()
		gh.infoErr = syntheticPipeTimeoutErr()

		s.SyncOnce(context.Background())
		proc.running = false
		s.SyncOnce(context.Background())
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on game close, got %d", clk.ActiveTimers())
		}
		clk.Advance(20 * time.Minute)
		if len(reporter.Pending()) != 0 {
			t.Fatalf("expected no staged report after game close")
		}
	})

	t.Run("game close while breaker open prevents staging at 15m", func(t *testing.T) {
		s, proc, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(1)
		gh.mapErr = syntheticPipeTimeoutErr()
		gh.infoErr = syntheticPipeTimeoutErr()

		st := s.SyncOnce(context.Background())
		if !st.CircuitOpen {
			t.Fatalf("expected breaker open")
		}
		proc.running = false
		clk.Advance(15 * time.Minute)
		if len(reporter.Pending()) != 0 {
			t.Fatalf("expected no staged report when game closed while breaker was open")
		}
	})

	t.Run("session end cancels incident", func(t *testing.T) {
		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = syntheticPipeTimeoutErr()
		gh.infoErr = syntheticPipeTimeoutErr()

		s.SyncOnce(context.Background())
		s.SetAuthenticated(false, "")
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on logout, got %d", clk.ActiveTimers())
		}
		clk.Advance(20 * time.Minute)
		if len(reporter.Pending()) != 0 {
			t.Fatalf("expected no staged report after session end")
		}
	})

	t.Run("Run shutdown cancels delayed timer", func(t *testing.T) {
		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = syntheticPipeTimeoutErr()
		gh.infoErr = syntheticPipeTimeoutErr()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.Run(ctx)
		}()

		// Wait until initial step arms the incident timer.
		deadline := time.Now().Add(2 * time.Second)
		for clk.ActiveTimers() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if clk.ActiveTimers() == 0 {
			cancel()
			<-done
			t.Fatal("expected Run initial step to arm survey timeout timer")
		}

		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not exit on cancel")
		}
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected delayed timer cancelled on Run shutdown, got %d active", clk.ActiveTimers())
		}
		clk.Advance(20 * time.Minute)
		if len(reporter.Pending()) != 0 {
			t.Fatalf("expected no staged report after Run shutdown")
		}
	})
}

func TestPauseStatusAloneDoesNotCancelSyncIncident(t *testing.T) {
	s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()

	presence := telemetry.NewPresenceReporter(telemetry.PresenceOptions{
		Target: fakePresenceTarget{},
		Snapshot: func() telemetry.LocalSnapshot {
			return telemetry.LocalSnapshot{ClientRunning: true, SelectedCharacter: "Reaper One", SelectedPaired: true}
		},
		Now: clk.Now,
	})

	s.SyncOnce(context.Background())
	if clk.ActiveTimers() != 1 {
		t.Fatalf("expected active sync timeout timer")
	}

	// Pause Status (presence telemetry) only; sync incident must stay active.
	paused, _ := presence.Pause(context.Background(), time.Hour)
	if !paused {
		t.Fatal("expected presence telemetry to be paused")
	}
	if clk.ActiveTimers() != 1 {
		t.Fatalf("Pause Status must not cancel sync timeout timer, got %d active", clk.ActiveTimers())
	}

	clk.Advance(15 * time.Minute)
	if len(reporter.Pending()) != 1 {
		t.Fatalf("expected sync timeout report to stage despite Pause Status, got %d", len(reporter.Pending()))
	}
	if presence.Status().CircuitOpen || reporter.BreakerSnapshot().CircuitOpen {
		t.Fatalf("independent presence and reporting breakers must remain untouched")
	}
}

func TestSurveyNonTimeoutErrorsKeepImmediateReporting(t *testing.T) {
	t.Run("human-readable error mentioning pipe_error and timeout is not gated", func(t *testing.T) {
		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = errors.New("ghostprotocol get_system_map: pipe_error reason: timeout")
		gh.infoErr = errors.New("ghostprotocol get_map_info: pipe_error reason: timeout")

		s.SyncOnce(context.Background())
		if len(reporter.Pending()) != 1 {
			t.Fatalf("expected unstructured error text to report immediately, got %d", len(reporter.Pending()))
		}
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected no timeout incident timer for unstructured error, got %d", clk.ActiveTimers())
		}
	})

	t.Run("structured pipe_error with non-timeout reason is not gated", func(t *testing.T) {
		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = &ghost.ProtocolError{Code: "pipe_error", Reason: "broken_pipe"}
		gh.infoErr = &ghost.ProtocolError{Code: "pipe_error", Reason: "broken_pipe"}

		s.SyncOnce(context.Background())
		if len(reporter.Pending()) != 1 {
			t.Fatalf("expected non-timeout pipe_error to report immediately, got %d", len(reporter.Pending()))
		}
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected no timeout incident timer for broken_pipe, got %d", clk.ActiveTimers())
		}
	})

	t.Run("arsenal survey upload error is not gated", func(t *testing.T) {
		s, _, _, ar, clk, reporter, _ := newSurveyTimeoutHarness(5)
		ar.surveyErr = errors.New("server 500")

		s.SyncOnce(context.Background())
		if len(reporter.Pending()) != 1 {
			t.Fatalf("expected arsenal survey error to report immediately, got %d", len(reporter.Pending()))
		}
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected no timeout incident timer for arsenal error, got %d", clk.ActiveTimers())
		}
	})
}

func TestSurveyPipeTimeoutNewIncidentAfterPreviousEndsRespectsDedupe(t *testing.T) {
	s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()

	// Incident 1 reaches 15m and is staged.
	s.SyncOnce(context.Background())
	clk.Advance(15 * time.Minute)
	pending := reporter.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected incident 1 staged, got %d", len(pending))
	}
	reporter.IgnorePending(pending[0].ID)

	// Recover to end incident 1.
	gh.mapErr = nil
	gh.infoErr = nil
	s.SyncOnce(context.Background())

	// Incident 2 starts within ErrorReporter's 1-hour dedupe window: suppressed by existing rate/dedupe limits.
	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()
	s.SyncOnce(context.Background())
	clk.Advance(15 * time.Minute)
	if len(reporter.Pending()) != 0 {
		t.Fatalf("expected incident 2 within 1h dedupe window to be suppressed, got %d", len(reporter.Pending()))
	}

	// Recover, advance past 1-hour dedupe window, start incident 3 -> staged.
	gh.mapErr = nil
	gh.infoErr = nil
	s.SyncOnce(context.Background())
	clk.Advance(61 * time.Minute)

	gh.mapErr = syntheticPipeTimeoutErr()
	gh.infoErr = syntheticPipeTimeoutErr()
	s.SyncOnce(context.Background())
	clk.Advance(15 * time.Minute)
	if len(reporter.Pending()) != 1 {
		t.Fatalf("expected incident 3 after dedupe window to stage, got %d", len(reporter.Pending()))
	}
}

func TestSurveyDeadlineBoundaryClassificationAndParentCancellation(t *testing.T) {
	t.Run("parent cancellation exits quietly without staging survey_sync_failed", func(t *testing.T) {
		s, _, gh, _, _, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = context.Canceled
		gh.infoErr = context.Canceled
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.SyncOnce(ctx)
		if pending := reporter.Pending(); len(pending) != 0 {
			t.Fatalf("expected 0 staged reports on parent cancellation, got %+v", pending)
		}
	})

	t.Run("ghostprotocol per-call deadline records ghostprotocol boundary and call_deadline_exceeded", func(t *testing.T) {
		s, _, gh, _, _, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = context.DeadlineExceeded
		gh.infoErr = context.DeadlineExceeded
		s.SyncOnce(context.Background())
		pending := reporter.Pending()
		if len(pending) != 1 {
			t.Fatalf("expected 1 staged report, got %d", len(pending))
		}
		if pending[0].Detail["boundary"] != "ghostprotocol" || pending[0].Detail["failure_class"] != "call_deadline_exceeded" {
			t.Fatalf("unexpected ghostprotocol deadline detail: %#v", pending[0].Detail)
		}
	})

	t.Run("arsenal request deadline records arsenal boundary and arsenal_deadline_exceeded", func(t *testing.T) {
		s, _, _, ar, _, reporter, _ := newSurveyTimeoutHarness(5)
		ar.surveyErr = context.DeadlineExceeded
		s.SyncOnce(context.Background())
		pending := reporter.Pending()
		if len(pending) != 1 {
			t.Fatalf("expected 1 staged report, got %d", len(pending))
		}
		if pending[0].Detail["boundary"] != "arsenal" || pending[0].Detail["failure_class"] != "arsenal_deadline_exceeded" {
			t.Fatalf("unexpected arsenal deadline detail: %#v", pending[0].Detail)
		}
	})

	t.Run("live ghostprotocol data.detail pipe_timeout envelope is gated behind 15m incident", func(t *testing.T) {
		const liveEnvelope = `{"data":{"code":"pipe_error","detail":{"pid":3688,"reason":"timeout"}},"message":"pipe to client pid 3688 failed: no reply before the deadline"}`
		runner := stubGhostRunner{fn: func(_ string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(liveEnvelope), errors.New("exit status 1")
		}}
		client := ghost.NewClient(ghost.ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, mapErr := client.GetSystemMap(context.Background(), "Reaper One", "30000001")
		_, infoErr := client.GetMapInfo(context.Background(), "Reaper One", "30000001")
		if !ghost.IsPipeTimeout(mapErr) || !ghost.IsPipeTimeout(infoErr) {
			t.Fatalf("expected real envelope wrapped as pipe timeout, got mapErr=%v infoErr=%v", mapErr, infoErr)
		}

		s, _, gh, _, clk, reporter, _ := newSurveyTimeoutHarness(5)
		gh.mapErr = mapErr
		gh.infoErr = infoErr
		s.SyncOnce(context.Background())
		if pending := reporter.Pending(); len(pending) != 0 {
			t.Fatalf("expected live pipe_timeout gated immediately, got %+v", pending)
		}
		clk.Advance(15 * time.Minute)
		if pending := reporter.Pending(); len(pending) != 1 {
			t.Fatalf("expected 1 staged report after 15m, got %d", len(pending))
		}
	})
}

func TestSyncerPipeTimeoutGatesAreIndependentAndClearTogetherOnLifecycleEvents(t *testing.T) {
	newAllScopesHarness := func() (*Syncer, *fakeProc, *fakeGhost, *fakeClock, *telemetry.ErrorReporter) {
		clk := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
		proc := &fakeProc{running: true}
		infest := 2
		planets := 4
		gh := &fakeGhost{
			clients: []ghost.GameClient{{CharacterID: "c1", CharacterName: "Reaper One", Paired: true}},
			known:   &ghost.KnownSystemsResult{Here: ghost.KnownSystem{ID: "30000001", Name: "SYS|001", Region: "RegA"}},
			smap:    &ghost.SystemMapData{SolarSystemID: "30000001", InfestationIndex: &infest},
			info:    &ghost.SystemMapInfo{SpectralClass: "K", PlanetCount: &planets},
		}
		ar := &fakeArsenal{
			systems: []arsenal.GraphSystem{{ID: "rec-1", SolarSystemID: "30000001", Name: "SYS|001"}},
		}
		reporter := telemetry.NewErrorReporter(telemetry.ErrorReporterOptions{
			Sink:          &fakeErrorSink{},
			Redactor:      telemetry.NewRedactor("Reaper One"),
			Scopes:        fakeScopes{"telemetry:write": true},
			HelperVersion: "1.2.3",
			Platform:      "linux",
			Now:           clk.Now,
		})
		reporter.SetAuthenticated(true)
		s := New(Options{
			ProcChecker:            proc,
			Ghost:                  gh,
			Arsenal:                ar,
			Scopes:                 fakeScopes{"map:read": true, "map:write": true, "killboard:write": true, "industry:write": true},
			MaxConsecutiveFailures: 5,
			Now:                    clk.Now,
			AfterFunc:              clk.AfterFunc,
			OnCollectionError: func(category, errorCode, summary string, detail map[string]any) {
				reporter.Report(telemetry.ErrorReport{
					Category:  category,
					ErrorCode: errorCode,
					Summary:   summary,
					Detail:    detail,
				})
			},
		})
		s.SetAuthenticated(true, "Reaper One")
		return s, proc, gh, clk, reporter
	}

	t.Run("survey success does not clear active killmail or mining timeout incidents", func(t *testing.T) {
		s, _, gh, clk, reporter := newAllScopesHarness()
		gh.killsErr = syntheticPipeTimeoutErr()
		gh.callErr = syntheticPipeTimeoutErr()

		s.SyncOnce(context.Background())
		if clk.ActiveTimers() != 2 {
			t.Fatalf("expected 2 independent timers (killmail + mining), got %d", clk.ActiveTimers())
		}

		// Survey continues succeeding at +5m; killmail and mining timers must keep running.
		clk.Advance(5 * time.Minute)
		s.SyncOnce(context.Background())
		if clk.ActiveTimers() != 2 {
			t.Fatalf("expected killmail + mining timers unaffected by survey success, got %d", clk.ActiveTimers())
		}

		clk.Advance(10 * time.Minute)
		pending := reporter.Pending()
		if len(pending) != 2 {
			t.Fatalf("expected 2 staged reports at 15m, got %+v", pending)
		}
		codes := map[string]bool{}
		for _, p := range pending {
			codes[p.ErrorCode] = true
		}
		if !codes["list_kill_reports_failed"] || !codes["list_game_messages_failed"] {
			t.Fatalf("expected both killmail and mining timeout reports, got %+v", pending)
		}
	})

	t.Run("pause sync, game close, and logout cancel all active syncer timers", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			action func(s *Syncer, proc *fakeProc)
		}{
			{"pause sync", func(s *Syncer, _ *fakeProc) { s.SetPaused(true) }},
			{"game close", func(s *Syncer, proc *fakeProc) { proc.running = false; s.SyncOnce(context.Background()) }},
			{"logout", func(s *Syncer, _ *fakeProc) { s.SetAuthenticated(false, "") }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, proc, gh, clk, reporter := newAllScopesHarness()
				gh.killsErr = syntheticPipeTimeoutErr()
				gh.callErr = syntheticPipeTimeoutErr()

				s.SyncOnce(context.Background())
				if clk.ActiveTimers() != 2 {
					t.Fatalf("expected 2 active timers, got %d", clk.ActiveTimers())
				}
				tc.action(s, proc)
				if clk.ActiveTimers() != 0 {
					t.Fatalf("expected all timers cancelled on %s, got %d", tc.name, clk.ActiveTimers())
				}
				clk.Advance(20 * time.Minute)
				if len(reporter.Pending()) != 0 {
					t.Fatalf("expected 0 staged reports after %s, got %+v", tc.name, reporter.Pending())
				}
			})
		}
	})
}
