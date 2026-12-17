package fitting

import (
	"testing"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
)

func sampleContent() Content {
	qt := 1
	return Content{
		SchemaVersion: 3,
		Layout: &arsenal.FittingLayout{
			Sections:    []arsenal.FittingLayoutSection{{ID: "0", PartTypeID: 98357, Root: true}, {ID: "1", PartTypeID: 99409}},
			Connections: []arsenal.FittingLayoutConnection{{SectionA: "0", ConnectorA: 5, SectionB: "1", ConnectorB: 3, Rotation: 0}},
		},
		Items: []arsenal.FittingItem{
			{ID: "m1", Kind: "interior", TypeID: 95302, Name: "Printer", SectionID: "0", Position: []int{1, 0, 2}},
			{ID: "m2", Kind: "exterior", TypeID: 95400, Name: "Turret", SectionID: "1", Point: "p1", QuarterTurns: &qt},
		},
		Links: []arsenal.FittingModuleLink{{OutputItemID: "m1", InputItemID: "m2"}},
	}
}

func TestFingerprintIgnoresNamesIDsAndOrderButNotPlacement(t *testing.T) {
	base := Fingerprint(sampleContent())

	renamed := sampleContent()
	renamed.Items[0].ID, renamed.Items[1].ID = "x9", "x8"
	renamed.Items[0].Name = "Something else"
	renamed.Links[0].OutputItemID, renamed.Links[0].InputItemID = "x9", "x8"
	online := true
	renamed.Items[0].Online = &online
	renamed.Items[0], renamed.Items[1] = renamed.Items[1], renamed.Items[0]
	renamed.Layout.Sections[0], renamed.Layout.Sections[1] = renamed.Layout.Sections[1], renamed.Layout.Sections[0]
	renamed.AssemblyID = "custom"
	if got := Fingerprint(renamed); got != base {
		t.Fatalf("cosmetic differences must not change the fingerprint")
	}

	moved := sampleContent()
	moved.Items[0].Position = []int{1, 0, 3}
	if Fingerprint(moved) == base {
		t.Fatalf("moving a module must change the fingerprint")
	}
	swapped := sampleContent()
	swapped.Items[1].TypeID = 95401
	if Fingerprint(swapped) == base {
		t.Fatalf("changing a module type must change the fingerprint")
	}
	rehull := sampleContent()
	rehull.Layout.Sections[1].PartTypeID = 99410
	if Fingerprint(rehull) == base {
		t.Fatalf("changing the hull must change the fingerprint")
	}
}

func TestPrefilterMatchesCountsAndIgnoresAssemblyLabel(t *testing.T) {
	p := &arsenal.FittingPayload{AssemblyID: "custom", Layout: sampleContent().Layout, Items: sampleContent().Items}
	two := 2
	ok := arsenal.SavedFittingSummary{AssemblyID: "16", InteriorCount: 1, ExteriorCount: 1, SectionCount: &two}
	if !Prefilter(ok, p) {
		t.Fatalf("matching counts should pass regardless of assembly label")
	}
	if Prefilter(arsenal.SavedFittingSummary{InteriorCount: 2, ExteriorCount: 1, SectionCount: &two}, p) {
		t.Fatalf("different module counts must be rejected")
	}
	three := 3
	if Prefilter(arsenal.SavedFittingSummary{InteriorCount: 1, ExteriorCount: 1, SectionCount: &three}, p) {
		t.Fatalf("different section counts must be rejected")
	}
}
