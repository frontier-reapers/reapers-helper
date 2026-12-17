package fitwatch

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/fitting"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

type fakeGhost struct {
	snap  *ghost.ShipSnapshot
	err   error
	calls int
}

func (f *fakeGhost) GetShipSnapshot(context.Context, string) (*ghost.ShipSnapshot, error) {
	f.calls++
	return f.snap, f.err
}

type fakeServer struct {
	list       []arsenal.SavedFittingSummary
	details    map[string]*arsenal.FittingDetail
	listErr    error
	detailGets int
}

func (s *fakeServer) ListFittings(context.Context) ([]arsenal.SavedFittingSummary, error) {
	return s.list, s.listErr
}

func (s *fakeServer) GetFitting(_ context.Context, id string) (*arsenal.FittingDetail, error) {
	s.detailGets++
	return s.details[id], nil
}

func snapshot(sectionType int) *ghost.ShipSnapshot {
	return &ghost.ShipSnapshot{
		ShipState: map[string]any{"ship_name": "Scout One", "type_name": "Assembly"},
		Sections: map[string]any{"sections": []any{
			map[string]any{"section_id": 10, "type_id": sectionType, "type_name": "Root", "root": true},
		}},
		Modules: map[string]any{"ship_powered": true, "modules": []any{
			map[string]any{"module_id": "m1", "type_id": 95302, "type_name": "Emergency Printer", "online": true,
				"placement": map[string]any{"section_id": 10, "x": -1, "y": -4, "level": 0, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		}},
		Links: map[string]any{"links": []any{}},
	}
}

// savedCopy turns the payload for snap into a differently named/ID'd saved fitting on the server.
func savedCopy(t *testing.T, snap *ghost.ShipSnapshot) (arsenal.SavedFittingSummary, *arsenal.FittingDetail) {
	t.Helper()
	insp := fitting.BuildFromSnapshot(snap, "", "")
	if !insp.CanSubmit {
		t.Fatalf("fixture must map: %s", insp.DeferredReason)
	}
	items := append([]arsenal.FittingItem(nil), insp.Payload.Items...)
	for i := range items {
		items[i].ID = "web-" + items[i].ID
		items[i].Name = "Renamed in web editor"
	}
	sec := len(insp.Payload.Layout.Sections)
	sum := arsenal.SavedFittingSummary{
		ID: "saved-1", Name: "Someone else's fit", AssemblyID: "16", Version: 1,
		InteriorCount: countKind(items, "interior"), ExteriorCount: countKind(items, "exterior"), PortCount: countKind(items, "port"), SectionCount: &sec,
	}
	return sum, &arsenal.FittingDetail{SavedFittingSummary: sum, SchemaVersion: insp.Payload.SchemaVersion, Layout: insp.Payload.Layout, Items: items}
}

func countKind(items []arsenal.FittingItem, kind string) int {
	n := 0
	for _, it := range items {
		if it.Kind == kind {
			n++
		}
	}
	return n
}

func TestCheckPromptsWhenNoSavedFitMatchesAndStopsAfterSubmit(t *testing.T) {
	gh := &fakeGhost{snap: snapshot(98357)}
	w := New(gh, &fakeServer{})
	p, err := w.Check(context.Background(), "Reaper One", nil)
	if err != nil || p == nil || p.Kind != KindSubmit || p.Fingerprint == "" || p.ShipName != "Scout One" {
		t.Fatalf("expected submit prompt, got %+v err=%v", p, err)
	}
	w.MarkKnown(p.Fingerprint)
	if again, _ := w.Check(context.Background(), "Reaper One", nil); again != nil {
		t.Fatalf("known fit must not prompt again: %+v", again)
	}
}

func TestCheckMatchesAnyTribeFitIgnoringNamesAndCachesDetails(t *testing.T) {
	snap := snapshot(98357)
	sum, detail := savedCopy(t, snap)
	srv := &fakeServer{list: []arsenal.SavedFittingSummary{sum}, details: map[string]*arsenal.FittingDetail{"saved-1": detail}}
	w := New(&fakeGhost{snap: snap}, srv)
	if p, err := w.Check(context.Background(), "c", nil); p != nil || err != nil {
		t.Fatalf("identical tribe fit must suppress the prompt: %+v %v", p, err)
	}
	// Force a re-check of the same content: the cached detail avoids another download.
	w2 := New(&fakeGhost{snap: snap}, srv)
	w2.details = w.details
	_, _ = w2.Check(context.Background(), "c", nil)
	if srv.detailGets != 1 {
		t.Fatalf("detail should be downloaded once and cached by id@version, got %d", srv.detailGets)
	}
}

func TestCheckHonoursDismissalDeclineAndServerErrors(t *testing.T) {
	snap := snapshot(98357)
	w := New(&fakeGhost{snap: snap}, &fakeServer{})
	p, _ := w.Check(context.Background(), "c", nil)
	if p == nil {
		t.Fatal("expected prompt")
	}
	if got, _ := w.Check(context.Background(), "c", func(fp string) bool { return fp == p.Fingerprint }); got != nil {
		t.Fatalf("permanently dismissed fit must not prompt")
	}
	w.Decline(p.Fingerprint)
	if got, _ := w.Check(context.Background(), "c", nil); got != nil {
		t.Fatalf("declined fit must not prompt this session")
	}

	failing := New(&fakeGhost{snap: snap}, &fakeServer{listErr: errors.New("503")})
	if got, err := failing.Check(context.Background(), "c", nil); got != nil || err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("server failure must surface as an error without a prompt: %+v %v", got, err)
	}
	ghostDown := New(&fakeGhost{err: errors.New("no_client")}, &fakeServer{})
	if _, err := ghostDown.Check(context.Background(), "c", nil); err == nil {
		t.Fatalf("ghost failure must surface")
	}
}

func TestCheckReportsUnsupportedHullOnceDeclined(t *testing.T) {
	w := New(&fakeGhost{snap: snapshot(987654321)}, &fakeServer{})
	p, err := w.Check(context.Background(), "c", nil)
	if err != nil || p == nil || p.Kind != KindUnsupported || len(p.Unsupported) != 1 {
		t.Fatalf("expected unsupported prompt, got %+v err=%v", p, err)
	}
	w.Decline(p.Fingerprint)
	if got, _ := w.Check(context.Background(), "c", nil); got != nil {
		t.Fatalf("declined unsupported prompt must stay hidden")
	}

	link := IssueURL(*p, "v1.2.3")
	u, err := url.Parse(link)
	if err != nil || u.Host != "github.com" || !strings.HasPrefix(u.Path, "/"+IssueRepo+"/issues/new") {
		t.Fatalf("unexpected issue url %q (%v)", link, err)
	}
	if body := u.Query().Get("body"); !strings.Contains(body, "type 987654321") || !strings.Contains(body, "v1.2.3") {
		t.Fatalf("issue body missing details: %q", body)
	}
}
