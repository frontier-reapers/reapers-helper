// Package killmail extracts Carbon-format killmails from GhostProtocol
// `list_kill_reports` output for submission to Reapers Arsenal Killboard v4.
package killmail

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Candidate represents a normalized killmail ready for POST /api/killboard/v4/submissions.
type Candidate struct {
	DedupeKey string
	RawText   string
}

// Extract inspects a `list_kill_reports` response map and returns submittable Carbon killmails
// plus a count of reports skipped due to undocumented/incomplete fields.
func Extract(resp map[string]any) (candidates []Candidate, skipped int) {
	if resp == nil {
		return nil, 0
	}
	var rows []any
	for _, key := range []string{"reports", "kills", "losses", "items", "kill_reports"} {
		if slice, ok := resp[key].([]any); ok {
			rows = append(rows, slice...)
		}
	}
	for _, item := range rows {
		m, ok := item.(map[string]any)
		if !ok {
			skipped++
			continue
		}
		if raw := firstString(m, "raw_text", "rawText", "carbon_text", "text"); raw != "" && strings.Contains(raw, "Victim:") {
			candidates = append(candidates, Candidate{
				DedupeKey: dedupeKey(firstString(m, "kill_id", "id"), raw),
				RawText:   strings.TrimSpace(raw),
			})
			continue
		}
		carbon, ok := formatStructured(m)
		if !ok {
			skipped++
			continue
		}
		candidates = append(candidates, Candidate{
			DedupeKey: dedupeKey(firstString(m, "kill_id", "id"), carbon),
			RawText:   carbon,
		})
	}
	return candidates, skipped
}

func formatStructured(m map[string]any) (string, bool) {
	ts := formatTimestamp(m["timestamp"], m["time"], m["occurred_at"])
	victimName := nestedString(m, "victim", "name")
	if victimName == "" {
		victimName = firstString(m, "victim_name", "victim")
	}
	ship := nestedString(m, "victim", "ship")
	if ship == "" {
		ship = firstString(m, "ship", "ship_name", "destroyed_ship")
	}
	system := firstString(m, "system", "solar_system_name", "system_name")
	if ts == "" || victimName == "" || ship == "" || system == "" {
		return "", false
	}

	dmgTaken := nestedInt(m, "victim", "damage_taken")
	if dmgTaken == 0 {
		dmgTaken = intVal(m["damage_taken"])
	}

	attackers, _ := m["attackers"].([]any)
	if len(attackers) == 0 {
		attackers, _ = m["involved_parties"].([]any)
	}
	if len(attackers) == 0 {
		return "", false
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", ts)
	fmt.Fprintf(&b, "Victim: %s\n", victimName)
	if corp := nestedString(m, "victim", "corp"); corp != "" {
		fmt.Fprintf(&b, "Corp: %s\n", corp)
	}
	fmt.Fprintf(&b, "Destroyed: %s\n", ship)
	fmt.Fprintf(&b, "System: %s\n", system)
	fmt.Fprintf(&b, "Damage Taken: %d\n", dmgTaken)
	b.WriteString("Involved parties:\n")

	finalBlowCount := 0
	for _, a := range attackers {
		am, ok := a.(map[string]any)
		if !ok {
			continue
		}
		name := firstString(am, "name", "character_name")
		if name == "" {
			continue
		}
		isFinal, _ := am["final_blow"].(bool)
		if !isFinal {
			isFinal, _ = am["is_final_blow"].(bool)
		}
		if isFinal {
			finalBlowCount++
			fmt.Fprintf(&b, "Name: %s (laid the final blow)\n", name)
		} else {
			fmt.Fprintf(&b, "Name: %s\n", name)
		}
		if corp := firstString(am, "corp", "corporation"); corp != "" {
			fmt.Fprintf(&b, "Corp: %s\n", corp)
		}
		if s := firstString(am, "ship", "ship_name"); s != "" {
			fmt.Fprintf(&b, "Ship: %s\n", s)
		}
		if w := firstString(am, "weapon", "weapon_name"); w != "" {
			fmt.Fprintf(&b, "Weapon: %s\n", w)
		}
		fmt.Fprintf(&b, "Damage Done: %d\n", intVal(am["damage_done"], am["damage"]))
	}
	if finalBlowCount != 1 {
		return "", false
	}

	writeItemSection(&b, "Destroyed items:", m["destroyed_items"])
	writeItemSection(&b, "Dropped items:", m["dropped_items"])
	return strings.TrimSpace(b.String()), true
}

func writeItemSection(b *strings.Builder, heading string, raw any) {
	b.WriteString(heading + "\n")
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		b.WriteString("(none)\n")
		return
	}
	wrote := false
	for _, elem := range items {
		switch v := elem.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				fmt.Fprintf(b, "%s\n", s)
				wrote = true
			}
		case map[string]any:
			name := firstString(v, "name", "type_name")
			if name == "" {
				continue
			}
			qty := intVal(v["quantity"], v["qty"])
			if qty > 1 {
				fmt.Fprintf(b, "%s, Qty: %d\n", name, qty)
			} else {
				fmt.Fprintf(b, "%s\n", name)
			}
			wrote = true
		}
	}
	if !wrote {
		b.WriteString("(none)\n")
	}
}

func formatTimestamp(candidates ...any) string {
	for _, c := range candidates {
		switch v := c.(type) {
		case string:
			s := strings.TrimSpace(v)
			if s == "" {
				continue
			}
			if len(s) == 19 && s[4] == '.' && s[7] == '.' {
				return s
			}
			for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05"} {
				if t, err := time.Parse(layout, s); err == nil {
					return t.UTC().Format("2006.01.02 15:04:05")
				}
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && n > 0 {
				return unixToCarbon(n)
			}
		case float64:
			if v > 0 {
				return unixToCarbon(int64(v))
			}
		case int64:
			if v > 0 {
				return unixToCarbon(v)
			}
		}
	}
	return ""
}

func unixToCarbon(v int64) string {
	if v > 1_000_000_000_000 {
		return time.UnixMilli(v).UTC().Format("2006.01.02 15:04:05")
	}
	return time.Unix(v, 0).UTC().Format("2006.01.02 15:04:05")
}

func dedupeKey(id, raw string) string {
	if id != "" {
		return "id:" + id
	}
	sum := sha256.Sum256([]byte(raw))
	return "sha:" + hex.EncodeToString(sum[:16])
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case json.Number:
			if s := strings.TrimSpace(v.String()); s != "" {
				return s
			}
		}
	}
	return ""
}

func nestedString(m map[string]any, parent, key string) string {
	sub, ok := m[parent].(map[string]any)
	if !ok {
		return ""
	}
	return firstString(sub, key)
}

func nestedInt(m map[string]any, parent, key string) int {
	sub, ok := m[parent].(map[string]any)
	if !ok {
		return 0
	}
	return intVal(sub[key])
}

func intVal(candidates ...any) int {
	for _, c := range candidates {
		switch x := c.(type) {
		case int:
			return x
		case int64:
			return int(x)
		case float64:
			return int(x)
		case json.Number:
			if i, err := x.Int64(); err == nil {
				return int(i)
			}
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return i
			}
		}
	}
	return 0
}
