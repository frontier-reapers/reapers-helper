package fitting

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

func liveStillnessModules() []any {
	return []any{
		map[string]any{"module_id": 1000000037739, "type_id": 98838, "type_name": "Hatch", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 1, "y": -5, "level": 2, "facing": "up", "quarter_turns": 1}},
		map[string]any{"module_id": 1000000037740, "type_id": 98614, "type_name": "Headlight", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 3, "y": 0, "level": 1, "facing": "x+", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000037741, "type_id": 98614, "type_name": "Headlight", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -3, "y": 0, "level": 1, "facing": "x-", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000037742, "type_id": 98692, "type_name": "Docking Clamp", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": 0, "y": 6, "level": 2, "port": []any{1000000037763, 1}}},
		map[string]any{"module_id": 1000000037743, "type_id": 95326, "type_name": "Thruster", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": 3, "y": -6, "level": 2, "facing": "y-", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000037744, "type_id": 95326, "type_name": "Thruster", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -3, "y": -6, "level": 2, "facing": "y-", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000037745, "type_id": 95317, "type_name": "Cutting Laser", "online": true, "charge": map[string]any{"type_id": 98801}, "placement": map[string]any{"section_id": 1000000037763, "x": 4, "y": 3, "level": 4, "facing": "x+", "quarter_turns": 2}},
		map[string]any{"module_id": 1000000037746, "type_id": 99274, "type_name": "CHISTA", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 1, "y": -2, "level": 1, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037747, "type_id": 98613, "type_name": "Headlight Controller", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 1, "y": -1, "level": 1, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037748, "type_id": 95486, "type_name": "Emergency Processor", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -1, "y": -5, "level": 1, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037749, "type_id": 95325, "type_name": "Capacitor", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 0, "y": -3, "level": 1, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037750, "type_id": 95325, "type_name": "Capacitor", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -1, "y": -3, "level": 1, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037751, "type_id": 95323, "type_name": "Command Pod", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": 0, "y": 0, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037752, "type_id": 95318, "type_name": "Emergency Generator", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -1, "y": -2, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037753, "type_id": 95303, "type_name": "Handling Room", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -1, "y": 0, "level": 1, "rotation": 0, "tip_x": 270, "tip_y": 0}},
		map[string]any{"module_id": 1000000037754, "type_id": 95302, "type_name": "Emergency Printer", "online": true, "placement": map[string]any{"section_id": 1000000037764, "x": -1, "y": -4, "level": 0, "rotation": 0, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037755, "type_id": 98308, "type_name": "Cargo Hold", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -3, "y": 3, "level": 2, "rotation": 270, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037756, "type_id": 95718, "type_name": "Gravity Sensor", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -1, "y": -5, "level": 2, "rotation": 0, "tip_x": 270, "tip_y": 0}},
		map[string]any{"module_id": 1000000037757, "type_id": 95324, "type_name": "Fuel Bay", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": 2, "y": -1, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037758, "type_id": 95324, "type_name": "Fuel Bay", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": 2, "y": -4, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037759, "type_id": 95324, "type_name": "Fuel Bay", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -2, "y": -1, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037760, "type_id": 95324, "type_name": "Fuel Bay", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -2, "y": -4, "level": 1, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037761, "type_id": 95320, "type_name": "Propulsion Engine R10", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": 1, "y": -4, "level": 4, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000037762, "type_id": 95319, "type_name": "Leap", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -2, "y": -4, "level": 2, "rotation": 90, "tip_x": 0, "tip_y": 0}},
		map[string]any{"module_id": 1000000045579, "type_id": 98872, "type_name": "Leap Booster", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -1, "y": -6, "level": 1, "facing": "y-", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000045719, "type_id": 98872, "type_name": "Leap Booster", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -1, "y": -6, "level": 3, "facing": "y-", "quarter_turns": 0}},
		map[string]any{"module_id": 1000000047145, "type_id": 99034, "type_name": "Displacement Shield", "online": true, "placement": map[string]any{"section_id": 1000000037763, "x": -1, "y": -4, "level": 2, "rotation": 0, "tip_x": 0, "tip_y": 0}},
	}
}

func assertPayloadValidAgainstCatalog(t *testing.T, cat Catalog, payload arsenal.FittingPayload) {
	t.Helper()
	secPart := make(map[string]string, len(payload.Layout.Sections))
	for _, s := range payload.Layout.Sections {
		secPart[s.ID] = stringFromInt(s.PartTypeID)
	}
	usedInterior := make(map[string]bool)
	usedExterior := make(map[string]bool)
	usedPort := make(map[string]bool)

	for _, item := range payload.Items {
		part, ok := cat.PartTypes[secPart[item.SectionID]]
		if !ok {
			t.Fatalf("missing partType for section %s", item.SectionID)
		}
		switch item.Kind {
		case "interior":
			valid := make(map[[3]int]bool, len(part.Cells))
			for _, c := range part.Cells {
				valid[c] = true
			}
			for dx := 0; dx < item.Size[0]; dx++ {
				for dy := 0; dy < item.Size[1]; dy++ {
					for dz := 0; dz < item.Size[2]; dz++ {
						cell := [3]int{item.Position[0] + dx, item.Position[1] + dy, item.Position[2] + dz}
						if !valid[cell] {
							t.Fatalf("interior item %s (%d) cell %v outside section %s part %s", item.Name, item.TypeID, cell, item.SectionID, secPart[item.SectionID])
						}
						key := cellKey(item.SectionID, cell)
						if usedInterior[key] {
							t.Fatalf("interior overlap at %s by %s", key, item.Name)
						}
						usedInterior[key] = true
					}
				}
			}
		case "exterior":
			found := false
			for _, ec := range part.ExteriorCells {
				if pointKey(ec.Cell, ec.Facing) == item.Point {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("exterior item %s point %s not in part %s", item.Name, item.Point, secPart[item.SectionID])
			}
			key := item.SectionID + ":" + item.Point
			if usedExterior[key] {
				t.Fatalf("duplicate exterior point %s", key)
			}
			usedExterior[key] = true
		case "port":
			if item.ConnectorID == nil {
				t.Fatalf("port item %s missing connectorId", item.Name)
			}
			key := item.SectionID + ":" + stringFromInt(*item.ConnectorID)
			if _, ok := part.Connectors[stringFromInt(*item.ConnectorID)]; !ok {
				t.Fatalf("port item %s connector %d missing in part %s", item.Name, *item.ConnectorID, secPart[item.SectionID])
			}
			if usedPort[key] {
				t.Fatalf("duplicate port %s", key)
			}
			usedPort[key] = true
		default:
			t.Fatalf("unexpected item kind %q", item.Kind)
		}
	}
}

func stringFromInt(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func cellKey(sec string, c [3]int) string {
	return sec + ":" + stringFromInt(c[0]) + "," + stringFromInt(c[1]) + "," + stringFromInt(c[2])
}

func pointKey(c [3]int, facing string) string {
	return stringFromInt(c[0]) + "," + stringFromInt(c[1]) + "," + stringFromInt(c[2]) + ":" + facing
}

func TestBuildFromSnapshotLiveStillnessComposite(t *testing.T) {
	cat, err := LoadCatalog()
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"ship_name": "Assembly #NJ-IYPL", "type_id": 95968, "type_name": "Assembly"},
		Sections: map[string]any{
			"sections": []any{
				map[string]any{
					"section_id": 1000000037763, "type_id": 99409, "type_name": "Exclave Utility Section 01v11", "root": false,
					"joints": []any{map[string]any{"connector": 3, "section_id": 1000000037764, "their_connector": 5}},
				},
				map[string]any{
					"section_id": 1000000037764, "type_id": 98357, "type_name": "Exclave General Root 02", "root": true,
					"joints": []any{map[string]any{"connector": 5, "section_id": 1000000037763, "their_connector": 3}},
				},
			},
		},
		Modules: map[string]any{
			"ship_powered": true,
			"modules":      liveStillnessModules(),
		},
		Links: map[string]any{
			"links": []any{
				map[string]any{"output_module_id": 1000000037747, "input_module_id": 1000000037740, "port_kind": 10},
			},
		},
	}

	insp := BuildFromSnapshot(snap, "", "Live Stillness composite")
	if !insp.CanSubmit || insp.Payload == nil {
		t.Fatalf("expected submittable fitting, got deferred: %s", insp.DeferredReason)
	}
	if len(insp.SkippedModules) != 0 {
		t.Fatalf("expected 0 skipped modules, got %v", insp.SkippedModules)
	}
	if insp.SectionCount != 2 || insp.ModuleCount != 27 || len(insp.MappedItems) != 27 {
		t.Fatalf("unexpected counts: sections=%d modules=%d mapped=%d", insp.SectionCount, insp.ModuleCount, len(insp.MappedItems))
	}
	if insp.PortCount != 1 || insp.LinkCount != 1 {
		t.Fatalf("unexpected port/link counts: port=%d link=%d", insp.PortCount, insp.LinkCount)
	}
	if insp.Payload.SchemaVersion != 3 || insp.Payload.SourceBuild != "3849587" {
		t.Fatalf("unexpected schema/build: %+v", insp.Payload)
	}
	if insp.Payload.ShipPowered == nil || !*insp.Payload.ShipPowered {
		t.Fatalf("expected shipPowered=true, got %v", insp.Payload.ShipPowered)
	}
	if len(insp.Payload.Layout.Connections) != 1 {
		t.Fatalf("expected 1 deduplicated joint, got %+v", insp.Payload.Layout.Connections)
	}
	assertPayloadValidAgainstCatalog(t, cat, *insp.Payload)
}

func TestBuildFromSnapshotCustomThreeSectionHull(t *testing.T) {
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"ship_name": "Merged Explorer", "type_name": "Assembly"},
		Sections: map[string]any{
			"sections": []any{
				map[string]any{"section_id": "200", "type_id": 98357, "root": true, "joints": []any{
					map[string]any{"connector": 5, "section_id": "201", "their_connector": 3},
					map[string]any{"connector": 3, "section_id": "202", "their_connector": 2},
				}},
				map[string]any{"section_id": "201", "type_id": 99409, "root": false, "joints": []any{
					map[string]any{"connector": 3, "section_id": "200", "their_connector": 5},
				}},
				map[string]any{"section_id": "202", "type_id": 99405, "root": false, "joints": []any{
					map[string]any{"connector": 2, "section_id": "200", "their_connector": 3},
				}},
			},
		},
		Modules: map[string]any{
			"modules": []any{
				map[string]any{"module_id": "10", "type_id": 95302, "placement": map[string]any{"section_id": "200", "x": -1, "y": -4, "level": 0}},
				map[string]any{"module_id": "11", "type_id": 98614, "placement": map[string]any{"section_id": "202", "x": 1, "y": 0, "level": 1, "facing": "x+", "quarter_turns": 0}},
			},
		},
	}

	insp := BuildFromSnapshot(snap, "Three Section Rig", "")
	if !insp.CanSubmit || insp.Payload == nil {
		t.Fatalf("expected custom 3-section fit to succeed, got deferred: %s", insp.DeferredReason)
	}
	if insp.SectionCount != 3 || len(insp.Payload.Layout.Connections) != 2 {
		t.Fatalf("unexpected layout: %+v", insp.Payload.Layout)
	}
}

func TestBuildFromSnapshotDefersMissingSectionsOrPlacement(t *testing.T) {
	insp := BuildFromSnapshot(&ghost.ShipSnapshot{
		ShipState: map[string]any{"name": "Empty"},
		Sections:  map[string]any{"sections": []any{}},
	}, "", "")
	if insp.CanSubmit || insp.DeferredReason == "" {
		t.Fatalf("expected deferred reason for missing sections, got %+v", insp)
	}

	insp2 := BuildFromSnapshot(&ghost.ShipSnapshot{
		ShipState: map[string]any{"name": "No Placement"},
		Sections:  map[string]any{"sections": []any{map[string]any{"section_id": "1", "type_id": 98357, "root": true}}},
		Modules:   map[string]any{"modules": []any{map[string]any{"type_id": 95302, "type_name": "Emergency Printer"}}},
	}, "", "")
	if insp2.CanSubmit || len(insp2.SkippedModules) != 1 {
		t.Fatalf("expected deferred due to missing coordinates, got %+v", insp2)
	}
}

func TestBuildFromSnapshotReportsUnsupportedHullSections(t *testing.T) {
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"ship_name": "Mystery", "type_name": "Assembly"},
		Sections: map[string]any{"sections": []any{
			map[string]any{"section_id": 1, "type_id": 98357, "type_name": "Exclave General Root 02", "root": true},
			map[string]any{"section_id": 2, "type_id": 987654321, "type_name": "Brand New Hull Section"},
		}},
		Modules: map[string]any{"modules": []any{}},
	}
	insp := BuildFromSnapshot(snap, "", "")
	if insp.CanSubmit || len(insp.Unsupported) != 1 || insp.Unsupported[0] != "Brand New Hull Section (type 987654321)" {
		t.Fatalf("unsupported section not reported: %+v", insp)
	}
	if !strings.Contains(insp.DeferredReason, "Unsupported hull/assembly") {
		t.Fatalf("reason = %q", insp.DeferredReason)
	}
}

func TestBuildFromSnapshotWithShowInfoSerialization(t *testing.T) {
	snap := &ghost.ShipSnapshot{
		ShipState: map[string]any{"name": "Assembly One", "type_name": "Assembly", "ship_item_id": "1000002216224"},
		Sections:  map[string]any{"sections": []any{map[string]any{"section_id": 10, "type_id": 98357, "type_name": "Exclave General Root 02", "root": true}}},
		Modules:   map[string]any{"ship_powered": true, "modules": []any{map[string]any{"module_id": "m1", "type_id": 95302, "type_name": "Emergency Printer", "online": true, "placement": map[string]any{"section_id": 10, "x": -1, "y": -4, "level": 0, "rotation": 0, "tip_x": 0, "tip_y": 0}}}},
	}
	attrID := 11
	itemID := "1000002216224"
	showInfo := &ghost.ShowInfo{
		Title:       "Assembly",
		TypeID:      95968,
		ItemID:      &itemID,
		Description: "",
		Attributes: []ghost.ShowInfoAttribute{
			{AttributeID: &attrID, Name: "Power Grid", Value: "0.0 / 3.8 MW"},
			{AttributeID: nil, Name: "Hull Class", Value: "Modular Assembly"},
		},
	}

	insp := BuildFromSnapshotWithShowInfo(snap, showInfo, "Assembly One", "With show info")
	if !insp.CanSubmit || insp.Payload == nil || insp.ShowInfo == nil || insp.Payload.ShipShowInfo == nil {
		t.Fatalf("expected showInfo on inspection and payload: %+v", insp)
	}
	raw, err := json.Marshal(insp.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	si, ok := decoded["shipShowInfo"].(map[string]any)
	if !ok {
		t.Fatalf("missing shipShowInfo in payload JSON: %s", string(raw))
	}
	if si["title"] != "Assembly" || si["itemId"] != "1000002216224" || si["description"] != "" {
		t.Fatalf("unexpected shipShowInfo header: %+v", si)
	}
	attrs := si["attributes"].([]any)
	if len(attrs) != 2 {
		t.Fatalf("expected 2 attributes, got %v", attrs)
	}
	second := attrs[1].(map[string]any)
	if v, exists := second["attributeId"]; !exists || v != nil {
		t.Fatalf("expected explicit null attributeId, got exists=%v val=%v", exists, v)
	}

	without := BuildFromSnapshot(snap, "No Info", "")
	if without.ShowInfo != nil || without.Payload == nil || without.Payload.ShipShowInfo != nil {
		t.Fatalf("expected nil shipShowInfo when omitted: %+v", without)
	}
	rawWithout, _ := json.Marshal(without.Payload)
	if strings.Contains(string(rawWithout), "shipShowInfo") {
		t.Fatalf("expected shipShowInfo omitted when nil: %s", string(rawWithout))
	}
}
