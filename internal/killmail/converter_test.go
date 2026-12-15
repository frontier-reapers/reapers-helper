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
