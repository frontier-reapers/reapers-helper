package killmail

import (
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
