// Package killmail extracts Carbon-format killmails from GhostProtocol
// `list_kill_reports` output for submission to Reapers Arsenal Killboard v4.
package killmail

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxSampleBytes  = 4000
	maxSampleString = 200
)

// AttributionAttacker links one emitted combatant seq index to its GhostProtocol character ID.
type AttributionAttacker struct {
	Seq         int    `json:"seq"`
	CharacterID string `json:"characterId"`
}

// Attribution carries optional non-Carbon participant ID hints for Arsenal historical tribe resolution.
type Attribution struct {
	Source            string                `json:"source"`
	VictimCharacterID string                `json:"victimCharacterId,omitempty"`
	Attackers         []AttributionAttacker `json:"attackers,omitempty"`
}

// Candidate represents a normalized killmail ready for POST /api/killboard/v4/submissions.
type Candidate struct {
	DedupeKey   string
	RawText     string
	Attribution *Attribution
}

// Unmapped describes a kill report (or whole response) the converter could not map.
// Sample is a size-bounded JSON rendering so the schema can be mapped later.
type Unmapped struct {
	Kind      string   `json:"kind,omitempty"`
	Code      string   `json:"code,omitempty"`
	Reason    string   `json:"reason"`
	Fields    []string `json:"fields"`
	Signature string   `json:"signature"`
	Sample    string   `json:"sample"`
}

// Result is the detailed outcome of Extract.
type Result struct {
	Candidates []Candidate
	Unmapped   []Unmapped
}

var (
	containerKeys = []string{"reports", "kills", "losses", "items", "kill_reports"}
	characterIDRE = regexp.MustCompile(`^(?:[1-9][0-9]{0,23}|0x[0-9a-fA-F]{1,64})$`)
	finalBlowRE   = regexp.MustCompile(`(?i)\s+\(laid the final blow\)$`)
)

// Extract inspects a `list_kill_reports` response map and returns submittable Carbon killmails
// plus a count of reports skipped due to undocumented/incomplete fields.
func Extract(resp map[string]any) (candidates []Candidate, skipped int) {
	res := ExtractDetailed(resp)
	return res.Candidates, len(res.Unmapped)
}

// ExtractDetailed is Extract plus a description of every report that could not be mapped.
func ExtractDetailed(resp map[string]any) Result {
	var res Result
	if resp == nil {
		return res
	}
	rows, found := collectRows(resp)
	if !found {
		if len(resp) > 0 {
			res.Unmapped = append(res.Unmapped, describe("unrecognized response container (no reports/kills/losses array)", resp))
		}
		return res
	}
	for _, item := range rows {
		cand, unmapped := mapRow(item)
		if unmapped != nil {
			res.Unmapped = append(res.Unmapped, *unmapped)
			continue
		}
		res.Candidates = append(res.Candidates, cand)
	}
	return res
}

func collectRows(resp map[string]any) (rows []any, found bool) {
	for _, key := range containerKeys {
		if slice, ok := resp[key].([]any); ok {
			rows = append(rows, slice...)
			found = true
		}
	}
	return rows, found
}

func mapRow(item any) (Candidate, *Unmapped) {
	m, ok := item.(map[string]any)
	if !ok {
		u := describe("report is not an object", item)
		return Candidate{}, &u
	}
	if raw := firstString(m, "raw_text", "rawText", "carbon_text", "text"); raw != "" && strings.Contains(raw, "Victim:") {
		return Candidate{DedupeKey: dedupeKey(firstString(m, "kill_id", "id"), raw), RawText: strings.TrimSpace(raw)}, nil
	}
	carbon, attr, code, reason := formatStructured(m)
	if reason != "" {
		u := describeWithCode(code, reason, m)
		return Candidate{}, &u
	}
	return Candidate{
		DedupeKey:   dedupeKey(firstString(m, "kill_id", "id"), carbon),
		RawText:     carbon,
		Attribution: attr,
	}, nil
}

func describe(reason string, v any) Unmapped {
	return describeWithCode("", reason, v)
}

func describeWithCode(code, reason string, v any) Unmapped {
	fields := topLevelFields(v)
	sum := sha256.Sum256([]byte(code + "|" + reason + "|" + strings.Join(fields, ",")))
	return Unmapped{
		Code:      code,
		Reason:    reason,
		Fields:    fields,
		Signature: hex.EncodeToString(sum[:6]),
		Sample:    sampleJSON(v),
	}
}

func topLevelFields(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	fields := make([]string, 0, len(m))
	for k := range m {
		fields = append(fields, k)
	}
	sort.Strings(fields)
	return fields
}

func sampleJSON(v any) string {
	raw, err := json.MarshalIndent(clip(v), "", "  ")
	if err != nil {
		return fmt.Sprintf("<unmarshalable: %v>", err)
	}
	if len(raw) > maxSampleBytes {
		return string(raw[:maxSampleBytes]) + "\n…(truncated)"
	}
	return string(raw)
}

func clip(v any) any {
	switch x := v.(type) {
	case string:
		if len(x) > maxSampleString {
			return x[:maxSampleString] + "…"
		}
		return x
	case []any:
		out := make([]any, 0, len(x))
		for i, e := range x {
			if i >= 5 {
				out = append(out, fmt.Sprintf("…(%d more)", len(x)-i))
				break
			}
			out = append(out, clip(e))
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = clip(e)
		}
		return out
	default:
		return v
	}
}

// victimInfo is the normalized victim of a structured report.
type victimInfo struct {
	name, corp, ship, characterID string
	damageTaken                   int
}

func victimOf(m map[string]any) victimInfo {
	v := victimInfo{
		name:        firstNonEmpty(nestedString(m, "victim", "name"), nestedString(m, "victim", "character"), nestedString(m, "victim", "character_name")),
		corp:        nestedString(m, "victim", "corp"),
		ship:        firstNonEmpty(nestedString(m, "victim", "ship"), nestedString(m, "victim", "ship_name"), nestedString(m, "victim", "ship_type")),
		characterID: firstNonEmpty(nestedID(m, "victim", "character_id"), nestedID(m, "victim", "id")),
		damageTaken: nestedInt(m, "victim", "damage_taken"),
	}
	if v.name == "" {
		v.name = firstString(m, "victim_name", "victim")
	}
	if v.corp == "" {
		v.corp = firstString(m, "victim_corp", "victim_corporation")
	}
	if v.ship == "" {
		v.ship = firstString(m, "victim_ship", "victim_ship_name", "ship", "ship_name", "destroyed_ship")
	}
	if v.characterID == "" {
		v.characterID = positiveIDString(m["victim_id"])
	}
	if v.damageTaken == 0 {
		v.damageTaken = intVal(m["damage_taken"])
	}
	return v
}

func reportSystem(m map[string]any) string {
	if s := firstString(m, "system", "solar_system_name", "system_name", "where", "location"); s != "" {
		return s
	}
	for _, key := range []string{"where", "location", "solar_system"} {
		if sub, ok := m[key].(map[string]any); ok {
			if s := firstString(sub, "name", "system", "system_name", "solar_system_name"); s != "" {
				return s
			}
		}
	}
	return ""
}

func attackersOf(m map[string]any) []any {
	for _, key := range []string{"attackers", "involved_parties"} {
		if list, _ := m[key].([]any); len(list) > 0 {
			return list
		}
	}
	return nil
}

// formatStructured converts a structured report into Carbon text plus optional
// GhostProtocol participant attribution hints. The third and fourth return values
// are a normalized reason code and human-readable reason when unmappable.
func formatStructured(m map[string]any) (string, *Attribution, string, string) {
	ts := formatTimestamp(m["kill_time"], m["timestamp"], m["time"], m["occurred_at"], m["killTime"])
	victim := victimOf(m)
	system := reportSystem(m)
	attackers := attackersOf(m)
	for _, check := range []struct {
		ok     bool
		code   string
		reason string
	}{
		{ts != "", "missing_timestamp", "missing or unparseable timestamp (tried kill_time, timestamp, time, occurred_at)"},
		{victim.name != "", "missing_victim_name", "missing victim name"},
		{victim.ship != "", "missing_victim_ship", "missing victim ship"},
		{system != "", "missing_system", "missing system (tried system, solar_system_name, system_name, where, location)"},
		{len(attackers) > 0, "missing_attackers", "missing attackers (tried attackers, involved_parties)"},
	} {
		if !check.ok {
			return "", nil, check.code, check.reason
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", ts)
	fmt.Fprintf(&b, "Victim: %s\n", victim.name)
	if victim.corp != "" {
		fmt.Fprintf(&b, "Corp: %s\n", victim.corp)
	}
	fmt.Fprintf(&b, "Destroyed: %s\n", victim.ship)
	fmt.Fprintf(&b, "System: %s\n", system)
	fmt.Fprintf(&b, "Damage Taken: %d\n", victim.damageTaken)
	b.WriteString("Involved parties:\n")
	finalBlows, finalBlowNamed, attackerRefs := writeAttackers(&b, attackers)
	if finalBlows == 0 {
		return "", nil, "missing_final_blow", "expected exactly one final-blow attacker, found 0"
	}
	if finalBlows > 1 {
		return "", nil, "multiple_final_blows", fmt.Sprintf("expected exactly one final-blow attacker, found %d", finalBlows)
	}
	if !finalBlowNamed {
		return "", nil, "missing_final_blow_identity", "final-blow attacker is marked but has no usable name or identified NPC type"
	}
	destroyed, dropped := splitItems(m)
	writeItemSection(&b, "Destroyed items:", destroyed)
	writeItemSection(&b, "Dropped items:", dropped)
	var attr *Attribution
	if victim.characterID != "" || len(attackerRefs) > 0 {
		attr = &Attribution{
			Source:            "ghost_protocol",
			VictimCharacterID: victim.characterID,
			Attackers:         attackerRefs,
		}
	}
	return strings.TrimSpace(b.String()), attr, "", ""
}

func writeAttackers(b *strings.Builder, attackers []any) (finalBlowCount int, finalBlowNamed bool, refs []AttributionAttacker) {
	seq := 0
	for _, a := range attackers {
		am, ok := a.(map[string]any)
		if !ok {
			continue
		}
		finalBlow := isFinalBlow(am)
		if finalBlow {
			finalBlowCount++
		}
		name := attackerName(am)
		if name == "" {
			continue
		}
		if finalBlow {
			finalBlowNamed = true
			fmt.Fprintf(b, "Name: %s (laid the final blow)\n", name)
		} else {
			fmt.Fprintf(b, "Name: %s\n", name)
		}
		writeAttackerDetails(b, am)
		if id := attackerCharacterID(am); id != "" {
			refs = append(refs, AttributionAttacker{Seq: seq, CharacterID: id})
		}
		seq++
	}
	return finalBlowCount, finalBlowNamed, refs
}

func attackerCharacterID(am map[string]any) string {
	if id := positiveIDString(am["character_id"]); id != "" {
		return id
	}
	return firstNonEmpty(nestedID(am, "character", "character_id"), nestedID(am, "character", "id"))
}

func nestedID(m map[string]any, parent, key string) string {
	sub, ok := m[parent].(map[string]any)
	if !ok {
		return ""
	}
	return positiveIDString(sub[key])
}

func formatFloatID(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f != math.Trunc(f) || f >= 1<<53 {
		return ""
	}
	return strconv.FormatInt(int64(f), 10)
}

func positiveIDString(raw any) string {
	switch x := raw.(type) {
	case json.Number:
		return numberIDString(x)
	case float64:
		return formatFloatID(x)
	case int:
		return signedIntID(int64(x))
	case int64:
		return signedIntID(x)
	case uint64:
		return uintID(x)
	case string:
		return validIDText(x)
	default:
		return ""
	}
}

func numberIDString(x json.Number) string {
	if i, err := x.Int64(); err == nil {
		return signedIntID(i)
	}
	if f, err := x.Float64(); err == nil {
		return formatFloatID(f)
	}
	return validIDText(x.String())
}

func signedIntID(v int64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

func uintID(v uint64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatUint(v, 10)
}

func validIDText(s string) string {
	trimmed := strings.TrimSpace(s)
	if !characterIDRE.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

func stripFinalBlowSuffix(name string) string {
	return strings.TrimSpace(finalBlowRE.ReplaceAllString(name, ""))
}

func attackerName(am map[string]any) string {
	if name := stripFinalBlowSuffix(firstString(am, "name", "character_name", "character")); name != "" {
		return name
	}
	if name := stripFinalBlowSuffix(nestedString(am, "character", "name")); name != "" {
		return name
	}
	// GhostProtocol provides the NPC type as the ship and an explicit zero
	// character ID. Match the Carbon label without guessing a pilot's name.
	if zeroCharacterID(am["character_id"]) {
		if ship := stripFinalBlowSuffix(firstString(am, "ship", "ship_name")); ship != "" {
			return ship + " / Unknown"
		}
	}
	return ""
}

func zeroCharacterID(raw any) bool {
	switch id := raw.(type) {
	case json.Number:
		return id == "0"
	case float64:
		return id == 0
	case int:
		return id == 0
	case int64:
		return id == 0
	case string:
		return strings.TrimSpace(id) == "0"
	default:
		return false
	}
}

func isFinalBlow(am map[string]any) bool {
	for _, key := range []string{"final_blow", "final-blow", "is_final_blow", "finalBlow"} {
		if v, ok := am[key].(bool); ok && v {
			return true
		}
	}
	return false
}

func writeAttackerDetails(b *strings.Builder, am map[string]any) {
	if corp := firstString(am, "corp", "corporation"); corp != "" {
		fmt.Fprintf(b, "Corp: %s\n", corp)
	}
	if s := firstString(am, "ship", "ship_name"); s != "" {
		fmt.Fprintf(b, "Ship: %s\n", s)
	}
	if w := firstString(am, "weapon", "weapon_name"); w != "" {
		fmt.Fprintf(b, "Weapon: %s\n", w)
	}
	fmt.Fprintf(b, "Damage Done: %d\n", intVal(am["damage_done"], am["damage"]))
}

// splitItems returns destroyed and dropped item lists. Ghost reports list one
// items array whose rows carry `dropped` and `destroyed` counts; older shapes
// carry separate destroyed_items / dropped_items arrays.
func splitItems(m map[string]any) (destroyed, dropped any) {
	if m["destroyed_items"] != nil || m["dropped_items"] != nil {
		return m["destroyed_items"], m["dropped_items"]
	}
	rows, _ := m["items"].([]any)
	var d, p []any
	for _, row := range rows {
		rm, ok := row.(map[string]any)
		if !ok {
			continue
		}
		name := firstString(rm, "name", "type_name")
		if name == "" {
			continue
		}
		if n := intVal(rm["destroyed"]); n > 0 {
			d = append(d, map[string]any{"name": name, "quantity": n})
		}
		if n := intVal(rm["dropped"]); n > 0 {
			p = append(p, map[string]any{"name": name, "quantity": n})
		}
	}
	return d, p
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
		if writeItem(b, elem) {
			wrote = true
		}
	}
	if !wrote {
		b.WriteString("(none)\n")
	}
}

func writeItem(b *strings.Builder, elem any) bool {
	switch v := elem.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			fmt.Fprintf(b, "%s\n", s)
			return true
		}
	case map[string]any:
		name := firstString(v, "name", "type_name")
		if name == "" {
			return false
		}
		if qty := intVal(v["quantity"], v["qty"]); qty > 1 {
			fmt.Fprintf(b, "%s, Qty: %d\n", name, qty)
		} else {
			fmt.Fprintf(b, "%s\n", name)
		}
		return true
	}
	return false
}

func formatTimestamp(candidates ...any) string {
	for _, c := range candidates {
		switch v := c.(type) {
		case string:
			if s := parseTimestampString(v); s != "" {
				return s
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && n > 0 {
				return unixToCarbon(n)
			}
			if f, err := v.Float64(); err == nil && f > 0 && f < 1e18 {
				return unixToCarbon(int64(f))
			}
		case float64:
			if v > 0 && v < 1e18 {
				return unixToCarbon(int64(v))
			}
		case int64:
			if v > 0 {
				return unixToCarbon(v)
			}
		case int:
			if v > 0 {
				return unixToCarbon(int64(v))
			}
		}
	}
	return ""
}

func parseTimestampString(v string) string {
	s := strings.TrimSpace(v)
	if s == "" {
		return ""
	}
	if len(s) == 19 && s[4] == '.' && s[7] == '.' {
		return s
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format("2006.01.02 15:04:05")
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func cleanSingleLine(s string) string {
	if strings.ContainsAny(s, "\r\n") {
		s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
	}
	return strings.TrimSpace(s)
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := cleanSingleLine(v); s != "" {
				return s
			}
		case json.Number:
			if s := cleanSingleLine(v.String()); s != "" {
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
			if f, err := x.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Abs(f) < 1e15 {
				return int(f)
			}
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				return i
			}
		}
	}
	return 0
}
