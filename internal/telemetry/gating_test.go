package telemetry

import (
	"context"
	"testing"
	"time"
)

type mutableScopes map[string]bool

func (m mutableScopes) HasScope(s string) bool { return m[s] }

func newGatingReporter(scopes mutableScopes) (*PresenceReporter, *fakeTarget) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	target := &fakeTarget{}
	snap := LocalSnapshot{
		ClientRunning: true, SameLocationCLI: true, SelectedCharacter: "Pilot", SelectedPaired: true,
		CurrentSystemID: "3001", CurrentSystemName: "SYS-A",
	}
	rep := NewPresenceReporter(PresenceOptions{
		Target:   target,
		Scopes:   scopes,
		Ships:    fakeShips{},
		Snapshot: func() LocalSnapshot { return snap },
		Now:      func() time.Time { return now },
	})
	return rep, target
}

func TestPresenceReportingRequiresEveryPrecondition(t *testing.T) {
	both := func() mutableScopes { return mutableScopes{"telemetry:write": true, "proximity:read": true} }
	cases := []struct {
		name                      string
		scopes                    mutableScopes
		auth, eligible, consented bool
		wantState                 string
	}{
		{"all satisfied", both(), true, true, true, "online"},
		{"no scopes", mutableScopes{}, true, true, true, "opt_in_required"},
		{"missing proximity:read", mutableScopes{"telemetry:write": true}, true, true, true, "opt_in_required"},
		{"missing telemetry:write", mutableScopes{"proximity:read": true}, true, true, true, "opt_in_required"},
		{"no current consent", both(), true, true, false, "opt_in_required"},
		{"ineligible account", both(), true, false, true, "ineligible"},
		{"logged out", both(), false, true, true, "offline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, target := newGatingReporter(tc.scopes)
			rep.SetAccount(tc.auth, tc.eligible, tc.consented)
			rep.Step(context.Background())
			if got := rep.Status().State; got != tc.wantState {
				t.Fatalf("state = %q, want %q", got, tc.wantState)
			}
			if tc.wantState != "online" && len(target.presenceCalls) != 0 {
				t.Fatalf("no presence may be sent, got %+v", target.presenceCalls)
			}
			if tc.wantState == "online" && len(target.presenceCalls) == 0 {
				t.Fatal("expected presence report")
			}
		})
	}
}

func TestPresenceStopsWhenScopeRevokedConsentOutdatedOrAccountChangesOrLogout(t *testing.T) {
	scopes := mutableScopes{"telemetry:write": true, "proximity:read": true}
	rep, target := newGatingReporter(scopes)
	ctx := context.Background()
	rep.SetAccount(true, true, true)
	rep.Step(ctx)
	if rep.Status().State != "online" {
		t.Fatalf("precondition: want online, got %+v", rep.Status())
	}

	assertNoNewReports := func(label string) {
		t.Helper()
		before := len(target.presenceCalls)
		rep.Step(ctx)
		for _, c := range target.presenceCalls[before:] {
			if c.Status == "online" {
				t.Fatalf("%s: online report sent: %+v", label, c)
			}
		}
	}
	reset := func() {
		scopes["telemetry:write"], scopes["proximity:read"] = true, true
		rep.SetAccount(true, true, true)
	}

	delete(scopes, "proximity:read") // revoked/narrowed after sign-in
	rep.SetAccount(true, true, true)
	assertNoNewReports("revoked proximity:read")
	if st := rep.Status(); st.State != "opt_in_required" || !st.ShowUpgradeModal || st.HasScopes {
		t.Fatalf("expected upgrade prompt after revocation, got %+v", st)
	}

	reset()
	rep.SetAccount(true, true, false) // consent version outdated or withdrawn
	assertNoNewReports("outdated consent")

	reset()
	rep.SetAccount(true, false, true) // switched to an ineligible account
	assertNoNewReports("account change to ineligible")
	if rep.Status().State != "ineligible" {
		t.Fatalf("want ineligible, got %q", rep.Status().State)
	}

	reset()
	rep.SetAccount(false, false, false) // logout
	assertNoNewReports("logout")
	st := rep.Status()
	if st.State != "offline" || len(st.Proximity) != 0 {
		t.Fatalf("logout must clear state and proximity, got %+v", st)
	}
}

func TestPauseStatusStopsReportingWithoutRequiringSyncState(t *testing.T) {
	scopes := mutableScopes{"telemetry:write": true, "proximity:read": true}
	rep, target := newGatingReporter(scopes)
	ctx := context.Background()
	rep.SetAccount(true, true, true)
	rep.Step(ctx)
	rep.Pause(ctx, 0)
	before := len(target.presenceCalls)
	rep.Step(ctx)
	for _, c := range target.presenceCalls[before:] {
		if c.Status == "online" {
			t.Fatalf("paused reporter sent online: %+v", c)
		}
	}
	if rep.Status().State != "paused" {
		t.Fatalf("want paused, got %q", rep.Status().State)
	}
	rep.Resume(ctx)
	if rep.Status().State == "paused" {
		t.Fatal("expected resume to clear pause")
	}
}
