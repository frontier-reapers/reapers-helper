package intel

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeCaller struct {
	calls []string
	resp  map[string]map[string]any
	err   map[string]error
}

func (f *fakeCaller) Call(_ context.Context, _ string, command string, _ map[string]any) (map[string]any, error) {
	f.calls = append(f.calls, command)
	if e := f.err[command]; e != nil {
		return nil, e
	}
	return f.resp[command], nil
}

func TestPrefillThrottlesGhostReadsToOncePerMinuteButRefreshesTime(t *testing.T) {
	assembly := "0x" + strings.Repeat("ab", 32)
	fc := &fakeCaller{resp: map[string]map[string]any{
		"list_nearby": {"objects": []any{
			map[string]any{"name": "Asteroid Belt", "kind": "belt", "distance_m": float64(12000), "ball_id": float64(7)},
			map[string]any{"name": "My Ship", "yours": true},
		}},
		"list_visible_structures": {"structures": []any{
			map[string]any{"name": "Smart Gate", "kind": "structure", "item_id": assembly, "distance": float64(850)},
		}},
	}}
	clock := time.Date(2026, 12, 17, 10, 0, 20, 0, time.UTC)
	p := NewPrefill(fc, func() time.Time { return clock })

	first := p.Suggest(context.Background(), "Reaper One", "J-241")
	if !first.Available || len(first.Sightings) != 2 || len(fc.calls) != 2 {
		t.Fatalf("unexpected first suggestion: %+v calls=%v", first, fc.calls)
	}
	if first.Sightings[0].Name != "Smart Gate" {
		t.Fatalf("nearest sighting should lead: %+v", first.Sightings)
	}
	if first.AssemblyID != assembly || !strings.Contains(first.Fact, "in J-241") || !strings.Contains(first.Fact, "Smart Gate (structure, 850 m)") {
		t.Fatalf("fact/assembly wrong: %+v", first)
	}
	if first.ObservedAtISO != "2026-12-17T10:00" {
		t.Fatalf("observed time = %q", first.ObservedAtISO)
	}

	clock = clock.Add(45 * time.Second)
	second := p.Suggest(context.Background(), "Reaper One", "J-241")
	if len(fc.calls) != 2 || second.ObservedAtISO != "2026-12-17T10:01" {
		t.Fatalf("within a minute Ghost must not be re-read but time must advance: calls=%v s=%+v", fc.calls, second)
	}

	clock = clock.Add(20 * time.Second)
	p.Suggest(context.Background(), "Reaper One", "J-241")
	if len(fc.calls) != 4 {
		t.Fatalf("after a minute Ghost should be re-read: %v", fc.calls)
	}

	p.Suggest(context.Background(), "Reaper One", "K-9")
	if len(fc.calls) != 6 {
		t.Fatalf("system change should refresh immediately: %v", fc.calls)
	}
}

func TestPrefillReportsFailuresAndStillThrottles(t *testing.T) {
	fc := &fakeCaller{err: map[string]error{
		"list_nearby":             errors.New("no_client"),
		"list_visible_structures": errors.New("no_client"),
	}}
	clock := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	p := NewPrefill(fc, func() time.Time { return clock })
	s := p.Suggest(context.Background(), "Reaper One", "J-241")
	if s.Available || !strings.Contains(s.Reason, "no_client") {
		t.Fatalf("failure should be reported: %+v", s)
	}
	p.Suggest(context.Background(), "Reaper One", "J-241")
	if len(fc.calls) != 2 {
		t.Fatalf("failed reads must not be retried inside the minute: %v", fc.calls)
	}
}

func TestParseSightingsToleratesUnknownShapes(t *testing.T) {
	if got := ParseSightings("list_nearby", map[string]any{"weird": []any{map[string]any{"title": "Wreck"}}}); len(got) != 1 || got[0].Name != "Wreck" {
		t.Fatalf("single array container should be used: %+v", got)
	}
	if got := ParseSightings("list_nearby", map[string]any{"a": []any{}, "b": []any{}}); len(got) != 0 {
		t.Fatalf("ambiguous containers must not guess: %+v", got)
	}
	multi := []Sighting{{ItemID: "0x" + strings.Repeat("1", 64)}, {ItemID: "0x" + strings.Repeat("2", 64)}}
	if singleAssemblyID(multi) != "" {
		t.Fatalf("ambiguous assembly ids must not be prefilled")
	}
}
