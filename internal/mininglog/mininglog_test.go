package mininglog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseAndLinesBuildServerCompatibleGamelog(t *testing.T) {
	resp := map[string]any{"messages": []any{
		map[string]any{"time": float64(1781000030), "kind": "info", "text": "You mined <color=0xff00ff00>24</color> units of Inkstone"},
		map[string]any{"time": float64(1781000000), "kind": "info", "text": "You mined 1,250 units of Metal-rich Ore"},
		map[string]any{"time": float64(1781000010), "kind": "warning", "text": "Your warp was declined"},
		map[string]any{"time": float64(0), "kind": "info", "text": "You mined 5 units of Ghost"},
		"junk",
	}}
	msgs := Parse(resp)
	if len(msgs) != 4 {
		t.Fatalf("Parse = %d messages, want 4", len(msgs))
	}
	lines, newest := Lines(msgs, 0)
	if len(lines) != 2 || newest != 1781000030 {
		t.Fatalf("Lines = %v newest=%d", lines, newest)
	}
	if !strings.HasPrefix(lines[0], "[ 2026.06.09 ") || !strings.HasSuffix(lines[0], "(mining) You mined 1,250 units of Metal-rich Ore") {
		t.Fatalf("unexpected first line %q", lines[0])
	}
	if !strings.HasSuffix(lines[1], "(mining) You mined 24 units of Inkstone") {
		t.Fatalf("markup should be stripped: %q", lines[1])
	}

	later, _ := Lines(msgs, 1781000030)
	if len(later) != 1 {
		t.Fatalf("since watermark should keep boundary second only, got %v", later)
	}
}

func TestParseAcceptsOnlyArrayContainerAndBatches(t *testing.T) {
	if got := Parse(map[string]any{"rows": []any{map[string]any{"time": float64(1), "text": "x"}}}); len(got) != 1 {
		t.Fatalf("single-array container not detected: %v", got)
	}
	if got := Parse(map[string]any{"a": []any{}, "b": []any{}}); got != nil && len(got) != 0 {
		t.Fatalf("ambiguous containers must not guess: %v", got)
	}
	lines := make([]string, 450)
	batches := Batches(lines, 200)
	if len(batches) != 3 || len(batches[2]) != 50 {
		t.Fatalf("batches = %d (last %d)", len(batches), len(batches[len(batches)-1]))
	}
}

func TestParseWithUseNumberFloatTimestamp(t *testing.T) {
	raw := `{"messages": [
		{"time": 1781000030.0, "kind": "info", "text": "You mined 24 units of Inkstone"},
		{"time": 0.0, "kind": "info", "text": "You mined 5 units of Ghost"},
		{"time": -10.0, "kind": "info", "text": "You mined 5 units of Neg"}
	]}`
	var resp map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	msgs := Parse(resp)
	if len(msgs) != 3 {
		t.Fatalf("Parse = %d messages, want 3", len(msgs))
	}
	lines, newest := Lines(msgs, 0)
	if len(lines) != 1 || newest != 1781000030 {
		t.Fatalf("Lines = %v newest=%d, want 1 line and newest=1781000030", lines, newest)
	}
	if !strings.HasPrefix(lines[0], "[ 2026.06.09 ") || !strings.HasSuffix(lines[0], "(mining) You mined 24 units of Inkstone") {
		t.Fatalf("unexpected line %q", lines[0])
	}
}
