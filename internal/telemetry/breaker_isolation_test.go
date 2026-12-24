package telemetry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBreakerBackoffGrowsCapsOpensAndRecovers(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	b := NewBreaker(3, time.Second, 4*time.Second)
	boom := errors.New("boom")

	b.RecordFailure(boom, now)
	if b.Allow(now) {
		t.Fatal("backoff must delay the next attempt")
	}
	if !b.Allow(now.Add(time.Second)) {
		t.Fatal("attempt must be allowed after the first backoff")
	}
	b.RecordFailure(boom, now)
	if snap := b.RecordFailure(boom, now); !snap.CircuitOpen {
		t.Fatalf("circuit must open after max failures: %+v", snap)
	}
	if b.Allow(now.Add(time.Hour)) {
		t.Fatal("open circuit must not allow attempts until re-armed")
	}
	if snap := b.Rearm(); snap.CircuitOpen || snap.ConsecutiveFailures != 0 {
		t.Fatalf("rearm must recover: %+v", snap)
	}
	if !b.Allow(now) {
		t.Fatal("recovered breaker must allow attempts")
	}
}

func TestPresenceAndErrorReporterBreakersAreIsolated(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	scopes := mutableScopes{"telemetry:write": true, "proximity:read": true}

	// Open the error-reporting breaker; presence must keep reporting.
	sink := &fakeErrorSink{err: errors.New("upload down")}
	errRep := newPrivacyReporter(sink, &now)
	for i := 0; i < DefaultMaxFailures; i++ {
		errRep.Report(ErrorReport{Category: "map", ErrorCode: string(rune('a' + i)), Summary: string(rune('a' + i))})
		_, _ = errRep.SendPending(context.Background(), "")
		now = now.Add(2 * time.Minute)
	}
	if !errRep.BreakerSnapshot().CircuitOpen {
		t.Fatal("precondition: error breaker open")
	}
	presence, target := newGatingReporter(scopes)
	presence.SetAccount(true, true, true)
	presence.Step(context.Background())
	if len(target.presenceCalls) == 0 || presence.Status().CircuitOpen {
		t.Fatalf("presence must be unaffected by the error-reporting breaker: %+v", presence.Status())
	}

	// Open the presence breaker; error reporting must still work.
	failing, ftarget := newGatingReporter(scopes)
	ftarget.err = errors.New("presence down")
	failing.SetAccount(true, true, true)
	for i := 0; i < DefaultMaxFailures*2 && !failing.Status().CircuitOpen; i++ {
		failing.Step(context.Background())
		failing.Trigger()
	}
	healthySink := &fakeErrorSink{}
	healthy := newPrivacyReporter(healthySink, &now)
	healthy.Report(ErrorReport{Category: "map", ErrorCode: "z", Summary: "z"})
	if sent, err := healthy.SendPending(context.Background(), ""); err != nil || !sent {
		t.Fatalf("error reporting must be unaffected by presence breaker: sent=%v err=%v", sent, err)
	}
}
