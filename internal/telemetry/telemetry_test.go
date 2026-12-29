package telemetry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

type fakeScopes struct{ allow map[string]bool }

func (f fakeScopes) HasScope(s string) bool { return f.allow[s] }

type fakeTarget struct {
	presenceCalls []arsenal.PresenceReportRequest
	proximity     []arsenal.ProximityPilot
	err           error
}

func (f *fakeTarget) ReportPresence(_ context.Context, req arsenal.PresenceReportRequest) (*arsenal.PresenceReportResponse, error) {
	f.presenceCalls = append(f.presenceCalls, req)
	if f.err != nil {
		return nil, f.err
	}
	return &arsenal.PresenceReportResponse{OK: true, Status: req.Status, Proximity: f.proximity}, nil
}
func (f *fakeTarget) RecordTelemetryConsent(_ context.Context, _ string) error { return nil }

type fakeShips struct{ ships []ghost.VisibleShip }

func (f fakeShips) ListVisibleShips(_ context.Context, _ string) ([]ghost.VisibleShip, error) {
	return f.ships, nil
}

type fakeErrorSink struct {
	reports []arsenal.CollectionErrorRequest
	err     error
}

func (f *fakeErrorSink) ReportCollectionError(_ context.Context, req arsenal.CollectionErrorRequest) error {
	f.reports = append(f.reports, req)
	return f.err
}

func TestRedactorScrubsNamesPathsTokensAndWallets(t *testing.T) {
	r := NewRedactor("Scetrov", "Wingman", "Ash")
	cases := []struct {
		name        string
		in          string
		mustContain []string
		mustScrub   []string
	}{
		{
			name:        "short known name uses word boundaries",
			in:          "crash while Ash fought Ash in ghostprotocol.exe",
			mustContain: []string{"crash", "ghostprotocol.exe", RedactedMarker},
			mustScrub:   []string{" Ash "},
		},
		{
			name:        "windows forward-slash, backslash, UNC, and WSL home paths",
			in:          `C:\Users\Alice\log.txt C:/Users/Bob/app \\filesrv\share\Users\Carol\cfg /mnt/c/Users/Dave/run /Users/Eve/Library`,
			mustContain: []string{RedactedMarker},
			mustScrub:   []string{"Alice", "Bob", "Carol", "Dave", "Eve"},
		},
		{
			name:        "IPv4, IPv6, and preserved version strings",
			in:          "connect 192.168.1.42 and 2001:db8:85a3::8a2e:370:7334 at 12:34:56 on v1.2.3.4 and 999.1.2.3",
			mustContain: []string{"12:34:56", "v1.2.3.4", "999.1.2.3", RedactedMarker},
			mustScrub:   []string{"192.168.1.42", "2001:db8:85a3::8a2e:370:7334"},
		},
		{
			name:        "bearer, jwt, opaque secret token, wallet, and email",
			in:          "Bearer tok.123 token=" + "opaque_" + strings.Repeat("a1", 14) + "z" + " alice@example.com 0x" + strings.Repeat("a", 64) + " telemetry_collection_error_rate_limited",
			mustContain: []string{"telemetry_collection_error_rate_limited", RedactedMarker},
			mustScrub:   []string{"tok.123", "opaque_" + strings.Repeat("a1", 14) + "z", "alice@example.com", strings.Repeat("a", 64)},
		},
		{
			name:        "embedded JSON name keys and quoted third-party role names",
			in:          `upstream error: {"name":"StrangerOne","author":"StrangerTwo"} for victim "StrangerThree" and pilot 'StrangerFour'`,
			mustContain: []string{RedactedMarker},
			mustScrub:   []string{"StrangerOne", "StrangerTwo", "StrangerThree", "StrangerFour"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := r.ScrubText(tc.in)
			for _, want := range tc.mustContain {
				if !strings.Contains(got, want) {
					t.Fatalf("expected %q preserved in %q", want, got)
				}
			}
			for _, banned := range tc.mustScrub {
				if strings.Contains(strings.ToLower(got), strings.ToLower(banned)) {
					t.Fatalf("expected %q redacted in %q", banned, got)
				}
			}
		})
	}
}

func TestErrorReporterDeduplicatesCapsAt24PerHourAndIsolatesBreaker(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{}
	rep := NewErrorReporter(ErrorReporterOptions{
		Sink:          sink,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		HelperVersion: "1.0.0",
		Platform:      "linux",
		Now:           func() time.Time { return now },
	})
	rep.SetAuthenticated(true)

	// Identical normalized errors collapse inside 1h once sent.
	rep.Report(ErrorReport{Category: "killmail", ErrorCode: "parse", Summary: "bad row 1"})
	sent1, err := rep.SendPending(context.Background(), "")
	if err != nil || !sent1 {
		t.Fatalf("expected first report sent, got sent=%v err=%v", sent1, err)
	}
	rep.Report(ErrorReport{Category: "killmail", ErrorCode: "parse", Summary: "bad row 2"})
	sent2, _ := rep.SendPending(context.Background(), "")
	if sent2 || len(rep.Pending()) != 0 {
		t.Fatalf("expected second report deduped within 1h, got sent2=%v pending=%d", sent2, len(rep.Pending()))
	}

	// Hard cap at 24/hr.
	for i := 0; i < 30; i++ {
		rep.Report(ErrorReport{Category: "map", ErrorCode: fmt.Sprintf("code_%d", i), Summary: fmt.Sprintf("unique error %c", 'a'+rune(i))})
		_, _ = rep.SendPending(context.Background(), "")
	}
	if len(sink.reports) != MaxErrorReportsPerHour {
		t.Fatalf("expected %d reports, got %d", MaxErrorReportsPerHour, len(sink.reports))
	}

	// Breaker opens after 5 consecutive upload failures without affecting anything else.
	now = now.Add(2 * time.Hour)
	sink.err = errors.New("boom")
	for i := 0; i < DefaultMaxFailures; i++ {
		rep.Report(ErrorReport{Category: "mining", ErrorCode: fmt.Sprintf("fail_%d", i), Summary: fmt.Sprintf("fail %c", 'a'+rune(i))})
		_, _ = rep.SendPending(context.Background(), "")
		now = now.Add(2 * time.Minute)
	}
	if !rep.BreakerSnapshot().CircuitOpen {
		t.Fatal("expected error reporter breaker to open")
	}
}

func TestPresenceReporterGatesSystemChangePauseAndGridHighlight(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "Scetrov",
		SelectedPaired:    true,
		CurrentSystemID:   "3001",
		CurrentSystemName: "SYS-A",
	}
	target := &fakeTarget{
		proximity: []arsenal.ProximityPilot{
			{CharacterID: "c1", GameID: "111", CharacterName: "Alpha", SolarSystemID: "3001", SolarSystemName: "SYS-A"},
			{CharacterID: "c2", GameID: "222", CharacterName: "Zulu", SolarSystemID: "3001", SolarSystemName: "SYS-A"},
		},
	}
	ships := fakeShips{ships: []ghost.VisibleShip{{PilotID: "222", PilotName: "Zulu", DistanceM: 4200}}}
	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Ships:         ships,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "1.4.2",
		Now:           func() time.Time { return now },
	})
	rep.SetAccount(true, true, true)
	rep.Step(context.Background())

	st := rep.Status()
	if st.State != "online" || !st.ShowWarning {
		t.Fatalf("unexpected initial state: %+v", st)
	}
	if len(st.Proximity) != 2 || st.Proximity[0].CharacterName != "Zulu" || !st.Proximity[0].VisibleOnGrid {
		t.Fatalf("expected Zulu highlighted first, got %+v", st.Proximity)
	}

	// Dismissing warning hides it for 7 days.
	rep.DismissWarning()
	if rep.Status().ShowWarning {
		t.Fatal("expected warning hidden after dismiss")
	}
	now = now.Add(WarningInterval)
	if !rep.Status().ShowWarning {
		t.Fatal("expected warning visible again after 7 days")
	}

	// Immediate update on solar system change after debounce.
	now = now.Add(DefaultSystemDebounce)
	snap.CurrentSystemID = "3002"
	snap.CurrentSystemName = "SYS-B"
	rep.Step(context.Background())
	if target.presenceCalls[len(target.presenceCalls)-1].SolarSystemID != "3002" {
		t.Fatalf("expected system change update, got %+v", target.presenceCalls)
	}

	if target.presenceCalls[0].HelperVersion != "1.4.2" {
		t.Fatalf("expected helperVersion on online request, got %+v", target.presenceCalls[0])
	}
	// Pause sends paused immediately and hides warning.
	rep.Pause(context.Background(), time.Hour)
	if rep.Status().State != "paused" || rep.Status().ShowWarning {
		t.Fatalf("expected paused state without warning, got %+v", rep.Status())
	}
	if target.presenceCalls[len(target.presenceCalls)-1].Status != "paused" || target.presenceCalls[len(target.presenceCalls)-1].HelperVersion != "1.4.2" {
		t.Fatalf("expected paused request with helperVersion, got %+v", target.presenceCalls[len(target.presenceCalls)-1])
	}

	// Timed pause auto-resumes after expiry.
	now = now.Add(61 * time.Minute)
	rep.Step(context.Background())
	if rep.Status().State != "online" {
		t.Fatalf("expected auto-resume online, got %+v", rep.Status())
	}
}

func TestErrorReporterPendingSendAndIgnoreBannerFlow(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{}
	changes := 0
	rep := NewErrorReporter(ErrorReporterOptions{
		Sink:          sink,
		Redactor:      NewRedactor("Alice"),
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		HelperVersion: "1.0.0",
		Platform:      "windows",
		OnChange:      func() { changes++ },
		Now:           func() time.Time { return now },
	})
	rep.SetAuthenticated(true)

	// Report stages redacted error without auto-uploading.
	rep.Report(ErrorReport{
		Category:  "killmail",
		ErrorCode: "parse",
		Summary:   "pilot Alice kill 1 failed",
	})
	if len(sink.reports) != 0 {
		t.Fatalf("expected no auto-upload, got %d", len(sink.reports))
	}
	pending := rep.Pending()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending report, got %d", len(pending))
	}
	if pending[0].SubjectLabel != "kill" || pending[0].Count != 1 {
		t.Fatalf("unexpected pending view: %+v", pending[0])
	}
	if strings.Contains(pending[0].Summary, "Alice") || !strings.Contains(pending[0].Summary, RedactedMarker) {
		t.Fatalf("expected redacted summary, got %q", pending[0].Summary)
	}

	// Duplicate normalized error increments count instead of duplicating banner.
	rep.Report(ErrorReport{
		Category:  "killmail",
		ErrorCode: "parse",
		Summary:   "pilot Alice kill 2 failed",
	})
	pending = rep.Pending()
	if len(pending) != 1 || pending[0].Count != 2 {
		t.Fatalf("expected deduplicated count=2, got %+v", pending)
	}

	// Ignoring suppresses identical fingerprint for 1 hour.
	if !rep.IgnorePending(pending[0].ID) {
		t.Fatal("expected IgnorePending to return true")
	}
	if len(rep.Pending()) != 0 {
		t.Fatalf("expected empty pending after ignore, got %+v", rep.Pending())
	}
	rep.Report(ErrorReport{
		Category:  "killmail",
		ErrorCode: "parse",
		Summary:   "pilot Alice kill 3 failed",
	})
	if len(rep.Pending()) != 0 {
		t.Fatal("expected ignored fingerprint to stay suppressed within 1 hour")
	}

	// Stage a system error and approve Send.
	rep.Report(ErrorReport{
		Category:  "location",
		ErrorCode: "survey_sync_failed",
		Summary:   "system upload timeout",
		Detail:    map[string]any{"pilot_name": "Alice", "system_count": 3},
	})
	pending = rep.Pending()
	if len(pending) != 1 || pending[0].SubjectLabel != "system" {
		t.Fatalf("expected pending system report, got %+v", pending)
	}
	if pending[0].HelperVersion != "1.0.0" || pending[0].Platform != "windows" {
		t.Fatalf("expected version/platform on pending view, got %+v", pending[0])
	}
	if pending[0].Detail["pilot_name"] != RedactedMarker || pending[0].Detail["system_count"] != 3 {
		t.Fatalf("expected redacted detail on pending view, got %+v", pending[0].Detail)
	}
	sent, err := rep.SendPending(context.Background(), pending[0].ID)
	if err != nil || !sent {
		t.Fatalf("expected SendPending success, got sent=%v err=%v", sent, err)
	}
	if rep.ReportedCount() != 1 || len(sink.reports) != 1 || len(rep.Pending()) != 0 {
		t.Fatalf("unexpected state after send: count=%d sink=%d pending=%d", rep.ReportedCount(), len(sink.reports), len(rep.Pending()))
	}
	gotReq := sink.reports[0]
	if gotReq.HelperVersion != pending[0].HelperVersion || gotReq.Platform != pending[0].Platform ||
		gotReq.Detail["pilot_name"] != pending[0].Detail["pilot_name"] {
		t.Fatalf("expected preview payload to match wire request: preview=%+v wire=%+v", pending[0], gotReq)
	}

	// Failed Send opens isolated breaker after max failures and never re-enqueues itself.
	sink.err = errors.New("server 500")
	for i := 0; i < DefaultMaxFailures; i++ {
		now = now.Add(2 * time.Minute)
		rep.Report(ErrorReport{
			Category:  "map",
			ErrorCode: fmt.Sprintf("map_err_%d", i),
			Summary:   fmt.Sprintf("map failure %c", 'a'+rune(i)),
		})
		p := rep.Pending()
		if len(p) != 1 {
			t.Fatalf("expected 1 pending report on iter %d, got %d", i, len(p))
		}
		_, sendErr := rep.SendPending(context.Background(), p[0].ID)
		if sendErr == nil {
			t.Fatalf("expected send error on iter %d", i)
		}
		// Remove failed entry so next iter tests isolated breaker cleanly.
		rep.IgnorePending(p[0].ID)
	}
	if !rep.BreakerSnapshot().CircuitOpen {
		t.Fatal("expected error reporter circuit breaker to open")
	}
	if changes == 0 {
		t.Fatal("expected OnChange callbacks to fire")
	}
}

func TestPresenceReporterRetriesFailedPauseAndReportsPersistedPauseOnStartup(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "Scetrov",
		SelectedPaired:    true,
		CurrentSystemID:   "3001",
		CurrentSystemName: "SYS-A",
	}
	target := &fakeTarget{}
	scopes := fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}}
	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        scopes,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "1.4.2",
		Now:           func() time.Time { return now },
	})
	rep.SetAccount(true, true, true)
	rep.Step(context.Background())
	if len(target.presenceCalls) != 1 || target.presenceCalls[0].Status != "online" {
		t.Fatalf("expected initial online call, got %+v", target.presenceCalls)
	}

	// Pause fails transiently on first attempt.
	target.err = errors.New("network down")
	rep.Pause(context.Background(), time.Hour)
	if len(target.presenceCalls) != 2 || target.presenceCalls[1].Status != "paused" {
		t.Fatalf("expected failed paused attempt, got %+v", target.presenceCalls)
	}

	// After backoff elapses and network recovers, Step retries paused once and stops.
	target.err = nil
	now = now.Add(10 * time.Second)
	rep.Step(context.Background())
	if len(target.presenceCalls) != 3 || target.presenceCalls[2].Status != "paused" || target.presenceCalls[2].PausedUntil == nil {
		t.Fatalf("expected retry of paused transition, got %+v", target.presenceCalls)
	}
	now = now.Add(1 * time.Minute)
	rep.Step(context.Background())
	if len(target.presenceCalls) != 3 {
		t.Fatalf("expected no duplicate paused calls once acked, got %d", len(target.presenceCalls))
	}

	// App restart with persisted Paused:true sends paused once on first Step, then stops.
	restartTarget := &fakeTarget{}
	pausedUntilISO := now.Add(30 * time.Minute).UTC().Format(time.RFC3339)
	restarted := NewPresenceReporter(PresenceOptions{
		Target:        restartTarget,
		Scopes:        scopes,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "1.4.2",
		Paused:        true,
		PausedUntil:   pausedUntilISO,
		Now:           func() time.Time { return now },
	})
	restarted.SetAccount(true, true, true)
	restarted.Step(context.Background())
	if len(restartTarget.presenceCalls) != 1 || restartTarget.presenceCalls[0].Status != "paused" {
		t.Fatalf("expected persisted pause reported on startup Step, got %+v", restartTarget.presenceCalls)
	}
	now = now.Add(1 * time.Minute)
	restarted.Step(context.Background())
	if len(restartTarget.presenceCalls) != 1 {
		t.Fatalf("expected no repeat paused calls after startup ack, got %d", len(restartTarget.presenceCalls))
	}

	// Timed pause expiry auto-resumes online.
	now = now.Add(35 * time.Minute)
	restarted.Step(context.Background())
	if restarted.Status().State != "online" {
		t.Fatalf("expected auto-resume online after persisted pause expiry, got %+v", restarted.Status())
	}
}

type failOnNthSink struct {
	failAt  int
	err     error
	reports []arsenal.CollectionErrorRequest
}

func (f *failOnNthSink) ReportCollectionError(_ context.Context, req arsenal.CollectionErrorRequest) error {
	if f.failAt > 0 && len(f.reports)+1 == f.failAt {
		return f.err
	}
	f.reports = append(f.reports, req)
	return nil
}

func TestErrorReporterSendAllStopsOnErrorAndRespectsCapAndIgnoreAllSuppresses(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sink := &failOnNthSink{failAt: 3, err: errors.New("upstream 502")}
	rep := NewErrorReporter(ErrorReporterOptions{
		Sink:          sink,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		HelperVersion: "1.0.0",
		Platform:      "windows",
		Now:           func() time.Time { return now },
	})
	rep.SetAuthenticated(true)

	for i := 0; i < 4; i++ {
		rep.Report(ErrorReport{
			Category:  "map",
			ErrorCode: fmt.Sprintf("err_%d", i),
			Summary:   fmt.Sprintf("failure %c", 'a'+rune(i)),
		})
	}
	sent, err := rep.SendAllPending(context.Background())
	if err == nil || sent != 2 {
		t.Fatalf("expected SendAllPending to send 2 and stop on 3rd error, got sent=%d err=%v", sent, err)
	}
	if len(rep.Pending()) != 2 {
		t.Fatalf("expected 2 remaining pending reports, got %d", len(rep.Pending()))
	}

	// IgnoreAllPending clears remaining and suppresses duplicates within 1h.
	ignored := rep.IgnoreAllPending()
	if ignored != 2 || len(rep.Pending()) != 0 {
		t.Fatalf("expected 2 ignored and 0 pending, got ignored=%d pending=%d", ignored, len(rep.Pending()))
	}
	rep.Report(ErrorReport{Category: "map", ErrorCode: "err_2", Summary: "failure c"})
	if len(rep.Pending()) != 0 {
		t.Fatal("expected ignored report to stay suppressed within 1h")
	}

	// Hourly cap enforcement in SendAllPending (2 already sent above -> at most 22 more in same hour).
	now = now.Add(10 * time.Second)
	sink.failAt = 0
	for i := 0; i < MaxErrorReportsPerHour; i++ {
		rep.Report(ErrorReport{
			Category:  "mining",
			ErrorCode: fmt.Sprintf("cap_%d", i),
			Summary:   fmt.Sprintf("cap %c", 'a'+rune(i)),
		})
	}
	sentCap, err := rep.SendAllPending(context.Background())
	if err != nil || sentCap != MaxErrorReportsPerHour-2 || len(sink.reports) != MaxErrorReportsPerHour {
		t.Fatalf("expected hourly cap enforced in SendAllPending: sentCap=%d total=%d err=%v", sentCap, len(sink.reports), err)
	}
}

func TestErrorReporter4xxBacksOffWithoutTrippingBreakerWhile5xxTrips(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{
		err: &arsenal.APIError{StatusCode: 429, Code: "telemetry_error_rate_limited"},
	}
	rep := NewErrorReporter(ErrorReporterOptions{
		Sink:          sink,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		HelperVersion: "1.0.0",
		Platform:      "windows",
		Now:           func() time.Time { return now },
	})
	rep.SetAuthenticated(true)
	rep.Report(ErrorReport{Category: "killmail", ErrorCode: "parse", Summary: "bad row"})

	for i := 0; i < DefaultMaxFailures+2; i++ {
		_, err := rep.SendPending(context.Background(), "")
		if err == nil {
			t.Fatalf("expected 429 error on attempt %d", i)
		}
		snap := rep.BreakerSnapshot()
		if snap.ConsecutiveFailures != 0 || snap.CircuitOpen || snap.NextRetryAt == "" {
			t.Fatalf("expected 429 to set NextRetryAt without incrementing breaker failures, got %+v", snap)
		}
		now = now.Add(2 * time.Minute)
	}
	if len(rep.Pending()) != 1 {
		t.Fatalf("expected entry kept pending after 429, got %d", len(rep.Pending()))
	}

	// Switch to 503: increments failures and opens breaker at DefaultMaxFailures.
	sink.err = &arsenal.APIError{StatusCode: 503, Code: "unavailable"}
	for i := 0; i < DefaultMaxFailures; i++ {
		_, err := rep.SendPending(context.Background(), "")
		if err == nil {
			t.Fatalf("expected 503 error on attempt %d", i)
		}
		now = now.Add(2 * time.Minute)
	}
	if !rep.BreakerSnapshot().CircuitOpen || rep.BreakerSnapshot().ConsecutiveFailures != DefaultMaxFailures {
		t.Fatalf("expected 503 to trip breaker, got %+v", rep.BreakerSnapshot())
	}
}

func TestPresenceReporterResetUpgradeDismissedAnd12MinuteStaleOffline(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "Scetrov",
		SelectedPaired:    true,
		CurrentSystemID:   "3001",
		CurrentSystemName: "SYS-A",
	}
	target := &fakeTarget{
		proximity: []arsenal.ProximityPilot{{CharacterID: "c1", CharacterName: "Alpha", SolarSystemID: "3001"}},
	}
	rep := NewPresenceReporter(PresenceOptions{
		Target:           target,
		Scopes:           fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Snapshot:         func() LocalSnapshot { return snap },
		HelperVersion:    "1.0.0",
		UpgradeDismissed: true,
		Now:              func() time.Time { return now },
	})

	// Unconsented with UpgradeDismissed:true hides modal until ResetUpgradeDismissed().
	rep.SetAccount(true, true, false)
	if rep.Status().ShowUpgradeModal || rep.Status().State != "opt_in_required" {
		t.Fatalf("expected modal hidden while dismissed, got %+v", rep.Status())
	}
	rep.ResetUpgradeDismissed()
	if !rep.Status().ShowUpgradeModal {
		t.Fatal("expected ResetUpgradeDismissed to re-enable ShowUpgradeModal")
	}

	// Go online, then fail heartbeats for 13 minutes (> ServerOfflineAfter = 12m).
	rep.SetAccount(true, true, true)
	rep.Step(context.Background())
	if rep.Status().State != "online" || len(rep.Status().Proximity) != 1 {
		t.Fatalf("expected online with proximity, got %+v", rep.Status())
	}
	target.err = errors.New("server unreachable")
	now = now.Add(6 * time.Minute)
	rep.Step(context.Background())
	if rep.Status().State != "online" {
		t.Fatalf("expected still online at 6m (< 12m), got %+v", rep.Status())
	}
	now = now.Add(7 * time.Minute) // 13m since last successful heartbeat
	rep.Step(context.Background())
	if rep.Status().State != "offline" || len(rep.Status().Proximity) != 0 {
		t.Fatalf("expected offline and cleared proximity after 13m without heartbeat, got %+v", rep.Status())
	}
}

type dynamicShips struct {
	ships []ghost.VisibleShip
	err   error
	calls int
}

func (d *dynamicShips) ListVisibleShips(_ context.Context, _ string) ([]ghost.VisibleShip, error) {
	d.calls++
	if d.err != nil {
		return nil, d.err
	}
	return d.ships, nil
}

func TestPresenceReporterMissingClientClearsShipsWithoutErrorFlood(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "Alpha",
		SelectedPaired:    true,
		CurrentSystemID:   "3001",
		CurrentSystemName: "SYS-A",
	}
	target := &fakeTarget{
		proximity: []arsenal.ProximityPilot{{CharacterID: "c2", GameID: "222", CharacterName: "Zulu", SolarSystemID: "3001"}},
	}
	ships := &dynamicShips{
		ships: []ghost.VisibleShip{{PilotID: "222", PilotName: "Zulu", DistanceM: 4200}},
	}
	errRep := NewErrorReporter(ErrorReporterOptions{
		Sink:   &fakeErrorSink{},
		Scopes: fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		Now:    func() time.Time { return now },
	})
	errRep.SetAuthenticated(true)

	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Ships:         ships,
		Errors:        errRep,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "1.0.0",
		Now:           func() time.Time { return now },
	})
	rep.SetAccount(true, true, true)

	// 1. Healthy scan highlights ship on grid.
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || len(st.Proximity) != 1 || !st.Proximity[0].VisibleOnGrid {
		t.Fatalf("expected online with VisibleOnGrid=true, got %+v", st)
	}

	// 2. Confirmed missing client clears stale cached ships, does not stage list_ships_failed, and keeps presence online.
	now = now.Add(6 * time.Minute)
	ships.err = &ghost.ProtocolError{Code: "no_client", Reason: "not_running"}
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || len(st.Proximity) != 1 || st.Proximity[0].VisibleOnGrid {
		t.Fatalf("expected online with stale grid ships cleared on missing client, got %+v", st)
	}
	if len(errRep.Pending()) != 0 {
		t.Fatalf("confirmed missing client must not stage list_ships_failed, got %+v", errRep.Pending())
	}

	// 3. Recovery on next eligible scan resumes grid highlighting immediately.
	now = now.Add(6 * time.Minute)
	ships.err = nil
	rep.Step(context.Background())
	if st := rep.Status(); !st.Proximity[0].VisibleOnGrid {
		t.Fatalf("expected grid ships to recover on next scan, got %+v", st)
	}

	// 4. Switching characters must not leak cached ships from previous character.
	now = now.Add(6 * time.Minute)
	snap.SelectedCharacter = "Bravo"
	ships.ships = nil
	rep.Step(context.Background())
	if st := rep.Status(); st.Proximity[0].VisibleOnGrid {
		t.Fatalf("expected cross-character cache cleared, got %+v", st)
	}

	// 5. Generic unclassified CLI exit remains observable via redacted list_ships_failed diagnostic and does not halt presence.
	now = now.Add(6 * time.Minute)
	ships.err = errors.New("ghostprotocol call-json failed: exit status 1")
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || st.CircuitOpen {
		t.Fatalf("failed ship scan must not halt presence or open presence breaker, got %+v", st)
	}
	if pending := errRep.Pending(); len(pending) != 1 || pending[0].ErrorCode != "list_ships_failed" {
		t.Fatalf("expected unclassified exit to stage list_ships_failed, got %+v", pending)
	}
}

func TestPresenceReporterHandlesRevokedCharacterAccessAndRecoversAfterReauth(t *testing.T) {
	// Verify structured denial classification distinguishes revocation from refreshable 401 and transient errors.
	if !arsenal.IsCharacterAccessDenied(&arsenal.APIError{StatusCode: 403, Code: "CHARACTER_REQUIRED"}) {
		t.Fatal("expected 403 CHARACTER_REQUIRED to be classified as character access denied")
	}
	if !arsenal.IsCharacterAccessDenied(&arsenal.APIError{StatusCode: 403, Code: "telemetry_not_eligible"}) {
		t.Fatal("expected 403 telemetry_not_eligible to be classified as character access denied")
	}
	if !arsenal.IsCharacterAccessDenied(&arsenal.APIError{StatusCode: 401, Code: "invalid_grant"}) {
		t.Fatal("expected 401 invalid_grant to be classified as character access denied")
	}
	if arsenal.IsCharacterAccessDenied(&arsenal.APIError{StatusCode: 401, Code: "unauthorized"}) {
		t.Fatal("plain 401 unauthorized must remain refreshable expiry, not terminal denial")
	}
	if arsenal.IsCharacterAccessDenied(&arsenal.APIError{StatusCode: 503, Code: "unavailable"}) {
		t.Fatal("503 unavailable must not be classified as character access denied")
	}

	now := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "PilotAlpha",
		SelectedPaired:    true,
		CurrentSystemID:   "3001",
		CurrentSystemName: "SYS-A",
	}
	target := &fakeTarget{
		proximity: []arsenal.ProximityPilot{{CharacterID: "c2", CharacterName: "Zulu", SolarSystemID: "3001"}},
	}
	errRep := NewErrorReporter(ErrorReporterOptions{
		Sink:   &fakeErrorSink{},
		Scopes: fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		Now:    func() time.Time { return now },
	})
	errRep.SetAuthenticated(true)

	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Errors:        errRep,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "1.0.0",
		Now:           func() time.Time { return now },
	})
	rep.SetAccount(true, true, true)

	// 1. Online with proximity.
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || len(st.Proximity) != 1 {
		t.Fatalf("expected online with proximity, got %+v", st)
	}

	// 2. Refreshable 401 expiry behaves as a transient failure (does not fail-closed permanently).
	now = now.Add(6 * time.Minute)
	target.err = &arsenal.APIError{StatusCode: 401, Code: "unauthorized"}
	rep.Step(context.Background())
	if st := rep.Status(); st.ConsecutiveFailures != 1 {
		t.Fatalf("expected refreshable 401 to record transient failure, got %+v", st)
	}
	// Token refreshes and next step recovers automatically.
	now = now.Add(1 * time.Minute)
	target.err = nil
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || st.ConsecutiveFailures != 0 {
		t.Fatalf("expected recovery after token refresh, got %+v", st)
	}

	// 3. Authoritative character access denial fails closed, drops stale proximity, and stops hammering retries.
	now = now.Add(6 * time.Minute)
	target.err = &arsenal.APIError{
		StatusCode: 403,
		Code:       "CHARACTER_REQUIRED",
		Raw:        `{"error":"CHARACTER_REQUIRED","character":"PilotAlpha","token":"secret-tok"}`,
	}
	rep.Step(context.Background())
	callsAfterDenial := len(target.presenceCalls)
	st := rep.Status()
	if st.State != "offline" || len(st.Proximity) != 0 {
		t.Fatalf("expected fail-closed offline with dropped proximity, got %+v", st)
	}
	if strings.Contains(st.LastError, "PilotAlpha") || strings.Contains(st.LastError, "secret-tok") {
		t.Fatalf("LastError leaked sensitive data: %q", st.LastError)
	}
	if !strings.Contains(strings.ToLower(st.LastError), "reconnect") {
		t.Fatalf("expected actionable reconnect guidance in LastError, got %q", st.LastError)
	}

	// Subsequent ticks must not hammer ReportPresence while denied.
	now = now.Add(10 * time.Minute)
	rep.Step(context.Background())
	if len(target.presenceCalls) != callsAfterDenial {
		t.Fatalf("expected no further ReportPresence calls while access denied: %d -> %d", callsAfterDenial, len(target.presenceCalls))
	}

	// 4. Restored authorization + consent via SetAccount resumes presence cleanly.
	target.err = nil
	rep.SetAccount(true, true, true)
	now = now.Add(1 * time.Minute)
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || len(st.Proximity) != 1 || st.LastError != "" {
		t.Fatalf("expected clean recovery after reauthorization, got %+v", st)
	}
}

func TestPresenceReporterInvalidTokenCharacterDenialAndPayloadStripping(t *testing.T) {
	var rechecks int
	var authorized bool
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "PilotAlpha",
		SelectedPaired:    true,
		CurrentSystemID:   "30019794",
		CurrentSystemName: "J51|221",
	}
	target := &fakeTarget{
		proximity: []arsenal.ProximityPilot{{CharacterID: "c2", CharacterName: "Zulu", SolarSystemID: "30019794"}},
	}
	errRep := NewErrorReporter(ErrorReporterOptions{
		Sink:   &fakeErrorSink{},
		Scopes: fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		Now:    func() time.Time { return now },
	})
	errRep.SetAuthenticated(true)

	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Errors:        errRep,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "0.2.3",
		Now:           func() time.Time { return now },
		RevalidateAccount: func(context.Context) bool {
			rechecks++
			return authorized
		},
	})
	rep.SetAccount(true, true, true)

	// 1. Transient invalid_token (expired) stays transient and strips RequestBody from summary.
	target.err = &arsenal.APIError{
		StatusCode:  401,
		Code:        "invalid_token",
		Description: "Invalid or expired access token",
		Raw:         `{"error":"invalid_token","error_description":"Invalid or expired access token"}`,
		Method:      "PUT",
		Path:        "/api/telemetry/presence",
		RequestBody: `{"status":"online","solarSystemId":"30019794","solarSystemName":"J51|221"}`,
	}
	rep.Step(context.Background())
	if st := rep.Status(); st.ConsecutiveFailures != 1 {
		t.Fatalf("expected expired invalid_token to record transient failure, got %+v", st)
	}
	pending := errRep.Pending()
	if len(pending) != 1 || pending[0].ErrorCode != "presence_update_failed" {
		t.Fatalf("expected 1 staged presence_update_failed report, got %+v", pending)
	}
	if strings.Contains(pending[0].Summary, "(payload:") || strings.Contains(pending[0].Summary, "30019794") || strings.Contains(pending[0].Summary, "J51|221") {
		t.Fatalf("presence_update_failed summary leaked request payload: %q", pending[0].Summary)
	}
	errRep.IgnorePending(pending[0].ID)

	// 2. Authoritative 401 invalid_token with character-not-authorized description fails closed without staging an error.
	now = now.Add(6 * time.Minute)
	target.err = &arsenal.APIError{
		StatusCode:  401,
		Code:        "invalid_token",
		Description: "Character access is not currently authorized",
		Raw:         `{"error":"invalid_token","error_description":"Character access is not currently authorized"}`,
		Method:      "PUT",
		Path:        "/api/telemetry/presence",
		RequestBody: `{"status":"online","solarSystemId":"30019794","solarSystemName":"J51|221"}`,
	}
	rep.Step(context.Background())
	callsAfterDenial := len(target.presenceCalls)
	st := rep.Status()
	if st.State != "offline" || len(st.Proximity) != 0 {
		t.Fatalf("expected fail-closed offline with cleared proximity, got %+v", st)
	}
	if len(errRep.Pending()) != 0 {
		t.Fatalf("revoked character access must not stage presence_update_failed, got %+v", errRep.Pending())
	}
	if strings.Contains(st.LastError, "30019794") || strings.Contains(st.LastError, "J51|221") || !strings.Contains(strings.ToLower(st.LastError), "reconnect") {
		t.Fatalf("unexpected LastError after denial: %q", st.LastError)
	}

	// Frequent ticks must not send presence or make unbounded account checks.
	now = now.Add(15 * time.Second)
	rep.Step(context.Background())
	if rechecks != 0 || len(target.presenceCalls) != callsAfterDenial {
		t.Fatal("retried too soon after character denial")
	}
	rep.Pause(context.Background(), 0)
	now = now.Add(time.Minute)
	rep.Step(context.Background())
	if rechecks != 0 || len(target.presenceCalls) != callsAfterDenial {
		t.Fatal("paused status must not recheck or send presence")
	}
	rep.Resume(context.Background())
	rep.Step(context.Background())
	if rechecks != 1 || len(target.presenceCalls) != callsAfterDenial || rep.Status().CircuitOpen {
		t.Fatal("an unsuccessful account check must not send presence or trip the breaker")
	}

	// Once Arsenal confirms authorization, the next step resumes presence.
	target.err = nil
	authorized = true
	now = now.Add(time.Minute)
	rep.Step(context.Background())
	if rechecks != 2 || len(target.presenceCalls) != callsAfterDenial {
		t.Fatal("account recheck must not send location")
	}
	rep.Step(context.Background())
	if st := rep.Status(); st.State != "online" || len(st.Proximity) != 1 || st.LastError != "" || len(target.presenceCalls) != callsAfterDenial+1 {
		t.Fatalf("expected recovery after reauthorization, got %+v", st)
	}
}

type fakeTestTimer struct {
	clock   *fakeTestClock
	dueAt   time.Time
	fn      func()
	stopped bool
	fired   bool
}

func (t *fakeTestTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := !t.stopped && !t.fired
	t.stopped = true
	return wasActive
}

type fakeTestClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTestTimer
}

func newFakeTestClock(start time.Time) *fakeTestClock {
	return &fakeTestClock{now: start}
}

func (c *fakeTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeTestClock) AfterFunc(d time.Duration, fn func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTestTimer{clock: c, dueAt: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	for {
		var next *fakeTestTimer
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

func (c *fakeTestClock) ActiveTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

func TestPresenceListShipsPipeTimeoutGatedBehind15MinuteIncident(t *testing.T) {
	timeoutErr := func() error {
		return &ghost.ProtocolError{
			Code:   "pipe_error",
			Reason: "timeout",
			Err:    errors.New(`ghostprotocol [--character PilotAlpha --program reapers-helper call-json] failed: {"data":{"code":"pipe_error","detail":{"pid":4242,"reason":"timeout"}},"message":"no reply"}`),
		}
	}

	newHarness := func() (*PresenceReporter, *dynamicShips, *LocalSnapshot, *fakeTestClock, *ErrorReporter) {
		clk := newFakeTestClock(time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC))
		snap := &LocalSnapshot{
			ClientRunning:     true,
			SameLocationCLI:   true,
			SelectedCharacter: "PilotAlpha",
			SelectedPaired:    true,
			CurrentSystemID:   "30019794",
			CurrentSystemName: "J51|221",
		}
		ships := &dynamicShips{
			ships: []ghost.VisibleShip{{PilotID: "222", PilotName: "Zulu", DistanceM: 4200}},
		}
		errRep := NewErrorReporter(ErrorReporterOptions{
			Sink:     &fakeErrorSink{},
			Redactor: NewRedactor("PilotAlpha"),
			Scopes:   fakeScopes{allow: map[string]bool{"telemetry:write": true}},
			Now:      clk.Now,
		})
		errRep.SetAuthenticated(true)
		rep := NewPresenceReporter(PresenceOptions{
			Target:        &fakeTarget{proximity: []arsenal.ProximityPilot{{CharacterID: "c2", CharacterName: "Zulu", SolarSystemID: "30019794"}}},
			Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
			Ships:         ships,
			Errors:        errRep,
			Snapshot:      func() LocalSnapshot { return *snap },
			HelperVersion: "0.2.6",
			Now:           clk.Now,
			AfterFunc:     clk.AfterFunc,
		})
		rep.SetAccount(true, true, true)
		return rep, ships, snap, clk, errRep
	}

	t.Run("transient timeout recovers without staging", func(t *testing.T) {
		rep, ships, _, clk, errRep := newHarness()
		ships.err = timeoutErr()

		rep.Step(context.Background())
		if len(errRep.Pending()) != 0 || clk.ActiveTimers() != 1 {
			t.Fatalf("expected 0 pending reports and 1 timer, got pending=%+v timers=%d", errRep.Pending(), clk.ActiveTimers())
		}

		clk.Advance(5 * time.Minute)
		ships.err = nil
		rep.Step(context.Background())
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected timer cancelled on recovery, got %d", clk.ActiveTimers())
		}
		clk.Advance(20 * time.Minute)
		if len(errRep.Pending()) != 0 {
			t.Fatalf("expected 0 staged reports after recovery, got %+v", errRep.Pending())
		}
	})

	t.Run("persistent timeout stages one redacted report at 15m", func(t *testing.T) {
		rep, ships, _, clk, errRep := newHarness()
		ships.err = timeoutErr()

		rep.Step(context.Background())
		clk.Advance(14*time.Minute + 59*time.Second)
		rep.Step(context.Background())
		if len(errRep.Pending()) != 0 {
			t.Fatalf("expected 0 staged reports before 15m boundary, got %+v", errRep.Pending())
		}

		clk.Advance(1 * time.Second)
		pending := errRep.Pending()
		if len(pending) != 1 {
			t.Fatalf("expected 1 staged report at 15m boundary, got %+v", pending)
		}
		p := pending[0]
		if p.Category != "location" || p.ErrorCode != "list_ships_failed" || p.Detail["failure_class"] != "pipe_error:timeout" || p.Detail["elapsed_seconds"] != 900 || p.Detail["failed_attempts"] != 2 {
			t.Fatalf("unexpected staged list_ships report: %+v", p)
		}
		for _, forbidden := range []string{"PilotAlpha", "4242", "--character", "--program"} {
			if strings.Contains(p.Summary, forbidden) {
				t.Fatalf("staged list_ships summary leaked %q: %q", forbidden, p.Summary)
			}
		}
	})

	t.Run("pause status, game close, and logout cancel active timer", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			action func(rep *PresenceReporter, snap *LocalSnapshot)
		}{
			{"pause status", func(rep *PresenceReporter, _ *LocalSnapshot) { rep.Pause(context.Background(), time.Hour) }},
			{"game close", func(_ *PresenceReporter, snap *LocalSnapshot) { snap.ClientRunning = false }},
			{"logout", func(rep *PresenceReporter, _ *LocalSnapshot) { rep.SetAccount(false, false, false) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rep, ships, snap, clk, errRep := newHarness()
				ships.err = timeoutErr()

				rep.Step(context.Background())
				if clk.ActiveTimers() != 1 {
					t.Fatalf("expected 1 active timer, got %d", clk.ActiveTimers())
				}
				tc.action(rep, snap)
				clk.Advance(20 * time.Minute)
				if clk.ActiveTimers() != 0 || len(errRep.Pending()) != 0 {
					t.Fatalf("expected timer cancelled and 0 staged reports after %s, timers=%d pending=%+v", tc.name, clk.ActiveTimers(), errRep.Pending())
				}
			})
		}
	})

	t.Run("non-timeout error still stages immediately", func(t *testing.T) {
		rep, ships, _, clk, errRep := newHarness()
		ships.err = errors.New("ghostprotocol call-json failed: exit status 1")

		rep.Step(context.Background())
		if clk.ActiveTimers() != 0 {
			t.Fatalf("expected no timer for non-timeout error, got %d", clk.ActiveTimers())
		}
		if pending := errRep.Pending(); len(pending) != 1 || pending[0].ErrorCode != "list_ships_failed" {
			t.Fatalf("expected immediate list_ships_failed report, got %+v", pending)
		}
	})
}

func TestPresenceReporterTimeoutsReportOnlyWhenBreakerOpens(t *testing.T) {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	snap := LocalSnapshot{
		ClientRunning:     true,
		SameLocationCLI:   true,
		SelectedCharacter: "PilotAlpha",
		SelectedPaired:    true,
		CurrentSystemID:   "30019794",
		CurrentSystemName: "J51|221",
	}
	target := &fakeTarget{err: context.DeadlineExceeded}
	errRep := NewErrorReporter(ErrorReporterOptions{
		Sink:   &fakeErrorSink{},
		Scopes: fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		Now:    func() time.Time { return now },
	})
	errRep.SetAuthenticated(true)
	rep := NewPresenceReporter(PresenceOptions{
		Target:        target,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true, "proximity:read": true}},
		Errors:        errRep,
		Snapshot:      func() LocalSnapshot { return snap },
		HelperVersion: "0.2.7",
		Now:           func() time.Time { return now },
	})
	rep.SetAccount(true, true, true)

	rep.Step(context.Background())
	if got := rep.Status(); got.ConsecutiveFailures != 1 || got.CircuitOpen {
		t.Fatalf("expected one recorded failure with breaker closed, got %+v", got)
	}
	if pending := errRep.Pending(); len(pending) != 0 {
		t.Fatalf("an isolated presence timeout must not stage a report, got %+v", pending)
	}

	for i := 0; i < 20 && !rep.Status().CircuitOpen; i++ {
		now = now.Add(time.Hour)
		rep.Step(context.Background())
	}
	if !rep.Status().CircuitOpen {
		t.Fatalf("expected breaker to open after repeated timeouts")
	}
	if pending := errRep.Pending(); len(pending) != 1 || pending[0].ErrorCode != "presence_update_failed" {
		t.Fatalf("expected one staged report once the breaker opened, got %+v", pending)
	}
}
