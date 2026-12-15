package fitting

import (
	"testing"

	"github.com/Scetrov/reapers-helper/internal/ghost"
)

func TestBuildFromSnapshotMapped(t *testing.T) {
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"name": "Scout Alpha", "type_name": "Reiver"},
		Sections: map[string]any{
			"assembly_id": "16",
			"sections":    []any{map[string]any{"id": "0"}},
		},
		Modules: map[string]any{
			"modules": []any{
				map[string]any{
					"module_id":  "m1",
					"type_id":    95302,
					"type_name":  "Crude Generator",
					"placement":  "interior",
					"section_id": "0",
					"position":   []any{0, 0, 0},
					"size":       []any{1, 1, 1},
					"rotation":   []any{0, 1, 2},
				},
				map[string]any{
					"module_id":  "m2",
					"type_id":    95317,
					"type_name":  "Light Turret",
					"placement":  "exterior",
					"section_id": "0",
					"point":      "0,0,0:x_positive",
				},
			},
		},
	}

	insp := BuildFromSnapshot(snap, "My Recon Fit", "Cycle 8 scout", "")
	if !insp.CanSubmit || insp.Payload == nil {
		t.Fatalf("expected submittable fitting, got deferred: %s", insp.DeferredReason)
	}
	if insp.Payload.AssemblyID != "16" || len(insp.Payload.Items) != 2 {
		t.Fatalf("unexpected payload: %+v", insp.Payload)
	}
}

func TestBuildFromSnapshotDefersUnsupportedOrMissingPlacement(t *testing.T) {
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"name": "Custom Hull"},
		Sections:  map[string]any{"sections": []any{map[string]any{"id": "0"}}},
		Modules: map[string]any{
			"modules": []any{
				map[string]any{"type_id": 95302, "type_name": "Crude Generator"},
			},
		},
	}

	insp := BuildFromSnapshot(snap, "", "", "")
	if insp.CanSubmit || insp.DeferredReason == "" {
		t.Fatalf("expected deferred reason for missing assembly_id, got %+v", insp)
	}

	// Even with template override, missing placement coordinates are cleanly deferred.
	insp2 := BuildFromSnapshot(snap, "", "", "2")
	if insp2.CanSubmit || len(insp2.SkippedModules) != 1 {
		t.Fatalf("expected deferred due to missing coordinates, got %+v", insp2)
	}
}
