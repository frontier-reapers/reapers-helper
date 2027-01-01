package killmail

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestExtractRawAndStructured(t *testing.T) {
	resp := map[string]any{
		"reports": []any{
			map[string]any{
				"kill_id":  "km-1",
				"raw_text": "2026.06.03 14:27:45\nVictim: Alpha\nDestroyed: Reiver\nSystem: SYS|001\nDamage Taken: 100\nInvolved parties:\nName: Bravo (laid the final blow)\nDamage Done: 100\nDestroyed items:\n(none)\nDropped items:\n(none)",
			},
			map[string]any{
				"id":        "km-2",
				"timestamp": "2026-06-04T15:30:00Z",
				"system":    "SYS|002",
				"victim":    map[string]any{"name": "Charlie", "ship": "Respawn", "damage_taken": 50},
				"attackers": []any{
					map[string]any{"name": "Delta", "final_blow": true, "damage_done": 50},
				},
				"dropped_items": []any{map[string]any{"name": "Crude Generator", "quantity": 1}},
			},
			map[string]any{
				"id": "incomplete",
			},
		},
	}

	got, skipped := Extract(resp)
	if len(got) != 2 || skipped != 1 {
		t.Fatalf("Extract = (%d candidates, %d skipped), want (2, 1)", len(got), skipped)
	}
	if !strings.Contains(got[1].RawText, "2026.06.04 15:30:00") ||
		!strings.Contains(got[1].RawText, "Name: Delta (laid the final blow)") ||
		!strings.Contains(got[1].RawText, "Crude Generator") {
		t.Fatalf("unexpected structured carbon text:\n%s", got[1].RawText)
	}
}

func TestExtractDocumentedGhostReportShape(t *testing.T) {
	resp := map[string]any{
		"kills": []any{
			map[string]any{
				"kill_time": float64(1781000000),
				"where":     "SYS|009",
				"victim":    map[string]any{"character": "Echo", "ship": "Reiver", "damage_taken": float64(75)},
				"attackers": []any{map[string]any{"character": "Foxtrot", "ship": "Wasp", "weapon": "Laser", "damage": float64(75), "final_blow": true}},
				"items":     []any{map[string]any{"name": "Crude Generator", "dropped": float64(2), "destroyed": float64(1)}},
			},
		},
	}
	res := ExtractDetailed(resp)
	if len(res.Candidates) != 1 || len(res.Unmapped) != 0 {
		t.Fatalf("got %d candidates, %d unmapped: %+v", len(res.Candidates), len(res.Unmapped), res.Unmapped)
	}
	text := res.Candidates[0].RawText
	for _, want := range []string{"Victim: Echo", "Destroyed: Reiver", "System: SYS|009", "Name: Foxtrot (laid the final blow)", "Destroyed items:\nCrude Generator", "Dropped items:\nCrude Generator, Qty: 2"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestExtractLossWithUnnamedFinalBlow(t *testing.T) {
	const payload = `{"losses":[{
		"attackers":[{"character_id":0,"damage":1579,"final_blow":true,"name":"","ship":"Grave Wright","weapon":""}],
		"damage_taken":1579,"items":[
			{"destroyed":1,"dropped":0,"type_id":98872,"type_name":"Leap Booster"},
			{"destroyed":0,"dropped":1,"type_id":98872,"type_name":"Leap Booster"}
		],
		"kill_id":2377,"kill_time":1798102228.0,"solar_system_id":30020359,"solar_system_name":"ECC-DKL",
		"victim_id":1234,"victim_name":"Test Pilot","victim_ship":"Assembly"
	}]}`
	var response map[string]any
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	if err := dec.Decode(&response); err != nil {
		t.Fatal(err)
	}
	res := ExtractDetailed(response)
	if len(res.Candidates) != 1 || len(res.Unmapped) != 0 {
		for _, u := range res.Unmapped {
			t.Logf("losses · %s", u.Reason)
		}
		t.Fatalf("got %d candidates and %d unmapped; want one candidate", len(res.Candidates), len(res.Unmapped))
	}
	text := res.Candidates[0].RawText
	for _, want := range []string{"Name: Grave Wright / Unknown (laid the final blow)", "Damage Done: 1579", "Destroyed items:\nLeap Booster", "Dropped items:\nLeap Booster"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestExtractDetailedReportsUnmappedSchemas(t *testing.T) {
	long := strings.Repeat("z", 500)
	resp := map[string]any{
		"kills": []any{
			map[string]any{"id": "x", "mystery": long, "victim": map[string]any{"name": "A"}},
			"not-an-object",
		},
	}
	res := ExtractDetailed(resp)
	if len(res.Candidates) != 0 || len(res.Unmapped) != 2 {
		t.Fatalf("got %d candidates, %d unmapped", len(res.Candidates), len(res.Unmapped))
	}
	first := res.Unmapped[0]
	if !strings.Contains(first.Reason, "timestamp") || first.Signature == "" || len(first.Fields) != 3 {
		t.Fatalf("unexpected unmapped detail: %+v", first)
	}
	if strings.Contains(first.Sample, long) || !strings.Contains(first.Sample, "mystery") {
		t.Fatalf("sample must keep field names but clip long values: %s", first.Sample)
	}

	container := ExtractDetailed(map[string]any{"rows": []any{}})
	if len(container.Unmapped) != 1 || !strings.Contains(container.Unmapped[0].Reason, "container") {
		t.Fatalf("unknown container should be reported: %+v", container.Unmapped)
	}
	if got := ExtractDetailed(map[string]any{}); len(got.Unmapped) != 0 {
		t.Fatalf("empty response is not an error: %+v", got)
	}
}

func TestExtractGhostReportWithUseNumberFloatTimestampAndFlatVictimShip(t *testing.T) {
	raw := `{
		"kills": [
			{
				"attackers": [
					{
						"character_id": 2112120508,
						"damage": 2100,
						"final_blow": true,
						"name": "Tauriskus",
						"ship": "Assembly",
						"weapon": "Cutting Laser"
					}
				],
				"damage_taken": 2100,
				"items": [],
				"kill_id": 1214,
				"kill_time": 1797699847.0,
				"solar_system_id": 30019815,
				"solar_system_name": "F5K|221",
				"victim_id": 2112120207,
				"victim_name": "Scotch",
				"victim_ship": "Assembly"
			},
			{
				"attackers": [
					{
						"character_id": 2112120508,
						"damage": 1293,
						"final_blow": true,
						"name": "Tauriskus",
						"ship": "Assembly",
						"weapon": "Cutting Laser"
					}
				],
				"damage_taken": 1293,
				"items": [
					{"destroyed": 3, "dropped": 0, "type_id": 95324, "type_name": "Fuel Bay"},
					{"destroyed": 0, "dropped": 1, "type_id": 95324, "type_name": "Fuel Bay"},
					{"destroyed": 1, "dropped": 0, "type_id": 95326, "type_name": "Thruster"},
					{"destroyed": 0, "dropped": 1, "type_id": 95326, "type_name": "Thruster"},
					{"destroyed": 1, "dropped": 0, "type_id": 98614, "type_name": "Headlight"}
				],
				"kill_id": 1030,
				"kill_time": 1797629235.0,
				"solar_system_id": 30019815,
				"solar_system_name": "F5K|221",
				"victim_id": 2112121219,
				"victim_name": "Ditch",
				"victim_ship": "Assembly"
			}
		]
	}`

	var resp map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode json: %v", err)
	}

	res := ExtractDetailed(resp)
	if len(res.Unmapped) != 0 || len(res.Candidates) != 2 {
		t.Fatalf("got %d candidates, %d unmapped: %+v", len(res.Candidates), len(res.Unmapped), res.Unmapped)
	}

	first := res.Candidates[0]
	if first.DedupeKey != "id:1214" {
		t.Fatalf("first DedupeKey = %q, want %q", first.DedupeKey, "id:1214")
	}
	for _, want := range []string{
		"2026.12.19 17:04:07",
		"Victim: Scotch",
		"Destroyed: Assembly",
		"System: F5K|221",
		"Damage Taken: 2100",
		"Name: Tauriskus (laid the final blow)",
		"Ship: Assembly",
		"Weapon: Cutting Laser",
		"Damage Done: 2100",
	} {
		if !strings.Contains(first.RawText, want) {
			t.Fatalf("first kill missing %q in:\n%s", want, first.RawText)
		}
	}

	second := res.Candidates[1]
	if second.DedupeKey != "id:1030" {
		t.Fatalf("second DedupeKey = %q, want %q", second.DedupeKey, "id:1030")
	}
	for _, want := range []string{
		"2026.12.18 21:27:15",
		"Victim: Ditch",
		"Destroyed: Assembly",
		"System: F5K|221",
		"Damage Taken: 1293",
		"Name: Tauriskus (laid the final blow)",
		"Ship: Assembly",
		"Weapon: Cutting Laser",
		"Damage Done: 1293",
		"Destroyed items:\nFuel Bay, Qty: 3\nThruster\nHeadlight",
		"Dropped items:\nFuel Bay\nThruster",
	} {
		if !strings.Contains(second.RawText, want) {
			t.Fatalf("second kill missing %q in:\n%s", want, second.RawText)
		}
	}
}

func TestFormatTimestampAndIntValJSONNumberEdgeCases(t *testing.T) {
	if got := formatTimestamp(json.Number("1797699847.75")); got != "2026.12.19 17:04:07" {
		t.Fatalf("fractional seconds = %q, want %q", got, "2026.12.19 17:04:07")
	}
	if got := formatTimestamp(json.Number("1797699847000.0")); got != "2026.12.19 17:04:07" {
		t.Fatalf("float milliseconds = %q, want %q", got, "2026.12.19 17:04:07")
	}
	for _, bad := range []any{
		json.Number("0"),
		json.Number("0.0"),
		json.Number("-1797699847.0"),
		json.Number("not-a-number"),
		json.Number("1e20"),
	} {
		if got := formatTimestamp(bad); got != "" {
			t.Fatalf("formatTimestamp(%v) = %q, want empty", bad, got)
		}
	}
	if got := formatTimestamp(1797699847); got != "2026.12.19 17:04:07" {
		t.Fatalf("int timestamp = %q, want %q", got, "2026.12.19 17:04:07")
	}
	if got := intVal(json.Number("2100.0")); got != 2100 {
		t.Fatalf("intVal(2100.0) = %d, want 2100", got)
	}
	if got := intVal(json.Number("not-a-number")); got != 0 {
		t.Fatalf("intVal(invalid) = %d, want 0", got)
	}
	if got := intVal(json.Number("1e20")); got != 0 {
		t.Fatalf("intVal(overflow) = %d, want 0", got)
	}
}

func TestExtractFinalBlowValidationContract(t *testing.T) {
	baseReport := func(id string, attackers []any) map[string]any {
		return map[string]any{
			"kill_id":      id,
			"kill_time":    float64(1781000000),
			"system":       "SYS|010",
			"victim":       map[string]any{"name": "VictimOne", "ship": "Reiver", "damage_taken": float64(150)},
			"attackers":    attackers,
			"items":        []any{},
			"damage_taken": float64(150),
		}
	}

	resp := map[string]any{
		"kills": []any{
			// 1. Zero final-blow markers: must be rejected as missing_final_blow without guessing by damage/order.
			baseReport("km-zero", []any{
				map[string]any{"name": "PilotA", "damage": float64(100), "final_blow": false},
				map[string]any{"name": "PilotB", "damage": float64(50)},
			}),
			// 2. Multiple final-blow markers: must be rejected as multiple_final_blows.
			baseReport("km-multi", []any{
				map[string]any{"name": "PilotA", "damage": float64(100), "final_blow": true},
				map[string]any{"name": "PilotB", "damage": float64(50), "is_final_blow": true},
			}),
			baseReport("km-multi-with-unnamed", []any{
				map[string]any{"name": "PilotA", "final_blow": true},
				map[string]any{"character_id": json.Number("42"), "ship": "Reiver", "final_blow": true},
			}),
			baseReport("km-unnamed-pilot", []any{
				map[string]any{"character_id": json.Number("42"), "ship": "Reiver", "final_blow": true},
			}),
			baseReport("km-unnamed-without-id", []any{
				map[string]any{"ship": "Reiver", "final_blow": true},
			}),
			// One explicit valid marker: must convert cleanly with either spelling.
			baseReport("km-one", []any{
				map[string]any{"name": "PilotA", "damage": float64(100), "final_blow": false},
				map[string]any{"name": "PilotB", "damage": float64(50), "final_blow": true},
			}),
			baseReport("km-hyphenated", []any{
				map[string]any{"name": "PilotA", "damage": float64(100), "final-blow": false},
				map[string]any{"name": "PilotB", "damage": float64(50), "final-blow": true},
			}),
		},
	}

	res := ExtractDetailed(resp)
	if len(res.Candidates) != 2 {
		t.Fatalf("expected 2 valid candidates, got %d", len(res.Candidates))
	}
	for i, key := range []string{"id:km-one", "id:km-hyphenated"} {
		candidate := res.Candidates[i]
		if candidate.DedupeKey != key || !strings.Contains(candidate.RawText, "Name: PilotB (laid the final blow)") {
			t.Fatalf("unexpected candidate for %s: %+v", key, candidate)
		}
	}
	wantCodes := []string{"missing_final_blow", "multiple_final_blows", "multiple_final_blows", "missing_final_blow_identity", "missing_final_blow_identity"}
	if len(res.Unmapped) != len(wantCodes) {
		t.Fatalf("expected %d unmapped reports, got %d", len(wantCodes), len(res.Unmapped))
	}
	for i, want := range wantCodes {
		if got := res.Unmapped[i].Code; got != want {
			t.Errorf("unmapped report %d: got %q, want %q", i, got, want)
		}
	}
	if res.Unmapped[0].Signature == res.Unmapped[1].Signature {
		t.Fatalf("expected distinct signatures for missing vs multiple final-blow reports")
	}
}

func TestExtractPreservesGhostProtocolAttributionIDs(t *testing.T) {
	const payload = `{
		"kills": [
			{
				"kill_id": 5001,
				"kill_time": 1798501045.0,
				"solar_system_name": "J51|221",
				"victim_id": 2112120207.0,
				"victim_name": "Herkules",
				"victim_ship": "Reiver",
				"damage_taken": 150,
				"attackers": [
					{"character_id": 999999, "damage": 10, "name": "", "ship": "Wasp"},
					{"character_id": 0, "damage": 20, "name": "", "ship": "Grave Wright"},
					{"character_id": 2112120508.0, "damage": 120, "final_blow": true, "name": "Morgoth", "ship": "Wasp", "weapon": "Laser"}
				],
				"items": []
			},
			{
				"kill_id": "raw-1",
				"victim_id": 12345,
				"raw_text": "2026.12.28 23:37:25\nVictim: CarbonPilot\nCorp: Reapers\nDestroyed: Reiver\nSystem: J51|221\nDamage Taken: 100\nInvolved parties:\nName: Attacker (laid the final blow)\nDamage Done: 100\nDestroyed items:\n(none)\nDropped items:\n(none)"
			}
		]
	}`
	var resp map[string]any
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	if err := dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	res := ExtractDetailed(resp)
	if len(res.Unmapped) != 0 || len(res.Candidates) != 2 {
		t.Fatalf("got %d candidates, %d unmapped: %+v", len(res.Candidates), len(res.Unmapped), res.Unmapped)
	}
	attr := res.Candidates[0].Attribution
	if attr == nil {
		t.Fatal("expected structured GhostProtocol candidate to include attribution")
	}
	if attr.Source != "ghost_protocol" || attr.VictimCharacterID != "2112120207" {
		t.Fatalf("unexpected attribution header: %+v", attr)
	}
	// First attacker was skipped (nameless non-zero ID), second was emitted at seq=0 (NPC with character_id=0 omitted),
	// third (Morgoth) was emitted at seq=1 with character_id=2112120508.
	if len(attr.Attackers) != 1 || attr.Attackers[0].Seq != 1 || attr.Attackers[0].CharacterID != "2112120508" {
		t.Fatalf("unexpected attacker attribution refs: %+v", attr.Attackers)
	}
	if res.Candidates[1].Attribution != nil {
		t.Fatalf("expected verbatim Carbon raw_text to leave Attribution nil, got %+v", res.Candidates[1].Attribution)
	}
}

type seqContractVector struct {
	Name                string         `json:"name"`
	Report              map[string]any `json:"report"`
	ExpectedRawText     string         `json:"expectedRawText"`
	ExpectedAttribution *Attribution   `json:"expectedAttribution"`
}

func TestAttributionSeqGoldenContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/attribution_seq_contract.json")
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var vectors []seqContractVector
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&vectors); err != nil {
		t.Fatalf("decode golden fixture: %v", err)
	}
	for _, vec := range vectors {
		t.Run(vec.Name, func(t *testing.T) {
			res := ExtractDetailed(map[string]any{"kills": []any{vec.Report}})
			if len(res.Unmapped) != 0 || len(res.Candidates) != 1 {
				t.Fatalf("got %d candidates, %d unmapped: %+v", len(res.Candidates), len(res.Unmapped), res.Unmapped)
			}
			got := res.Candidates[0]
			if got.RawText != vec.ExpectedRawText {
				t.Fatalf("RawText mismatch:\ngot:\n%s\nwant:\n%s", got.RawText, vec.ExpectedRawText)
			}
			if !reflect.DeepEqual(got.Attribution, vec.ExpectedAttribution) {
				t.Fatalf("Attribution mismatch:\ngot:  %+v\nwant: %+v", got.Attribution, vec.ExpectedAttribution)
			}
		})
	}
}

func TestPositiveIDStringEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{name: "zero_int", in: 0, want: ""},
		{name: "negative_int64", in: int64(-42), want: ""},
		{name: "uint64_large", in: uint64(18446744073709551615), want: "18446744073709551615"},
		{name: "json_number_float", in: json.Number("2112120508.0"), want: "2112120508"},
		{name: "hex_valid", in: " 0xAbC123 ", want: "0xAbC123"},
		{name: "hex_too_long", in: "0x" + strings.Repeat("a", 65), want: ""},
		{name: "bad_leading_zero", in: "0123", want: ""},
		{name: "non_numeric", in: "pilot", want: ""},
	}
	for _, tc := range cases {
		if got := positiveIDString(tc.in); got != tc.want {
			t.Errorf("%s: positiveIDString(%v) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}
