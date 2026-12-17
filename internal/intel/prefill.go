// Package intel builds SITREP form suggestions from GhostProtocol `list_nearby`
// and `list_visible_structures` output.
package intel

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MinRefreshInterval is the minimum time between GhostProtocol reads.
const MinRefreshInterval = time.Minute

const maxSightings = 25

var suiObjectID = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)

// Sighting is one nearby object or visible structure.
type Sighting struct {
	Source    string  `json:"source"`
	Name      string  `json:"name"`
	Kind      string  `json:"kind,omitempty"`
	ItemID    string  `json:"itemId,omitempty"`
	DistanceM float64 `json:"distanceM,omitempty"`
}

// Suggestion is the pre-fill payload for the SITREP form.
type Suggestion struct {
	Available     bool       `json:"available"`
	Reason        string     `json:"reason,omitempty"`
	SystemName    string     `json:"systemName,omitempty"`
	ObservedAtISO string     `json:"observedAtIso"`
	Fact          string     `json:"fact,omitempty"`
	AssemblyID    string     `json:"assemblyId,omitempty"`
	Sightings     []Sighting `json:"sightings,omitempty"`
	ReadAt        string     `json:"readAt,omitempty"`
}

// Caller is the subset of the GhostProtocol client used by Prefill.
type Caller interface {
	Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error)
}

// Prefill reads nearby objects and visible structures at most once per MinRefreshInterval
// and serves the cached result (with a fresh observed time) in between.
type Prefill struct {
	caller      Caller
	now         func() time.Time
	minInterval time.Duration

	mu        sync.Mutex
	lastRead  time.Time
	character string
	system    string
	sightings []Sighting
	readErr   string
}

// NewPrefill constructs a Prefill. A nil now defaults to time.Now.
func NewPrefill(caller Caller, now func() time.Time) *Prefill {
	if now == nil {
		now = time.Now
	}
	return &Prefill{caller: caller, now: now, minInterval: MinRefreshInterval}
}

// SetMinInterval changes the minimum time between GhostProtocol reads (never below MinRefreshInterval).
func (p *Prefill) SetMinInterval(d time.Duration) {
	if d < MinRefreshInterval {
		d = MinRefreshInterval
	}
	p.mu.Lock()
	p.minInterval = d
	p.mu.Unlock()
}

// Suggest returns the current suggestion for the character/system. When the
// previous read is younger than MinRefreshInterval (and the character and
// system are unchanged) no GhostProtocol command is issued.
func (p *Prefill) Suggest(ctx context.Context, character, system string) Suggestion {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	stale := p.lastRead.IsZero() || now.Sub(p.lastRead) >= p.minInterval ||
		p.character != character || p.system != system
	if stale {
		p.refreshLocked(ctx, character, system, now)
	}
	return p.buildLocked(now)
}

func (p *Prefill) refreshLocked(ctx context.Context, character, system string, now time.Time) {
	p.lastRead = now
	p.character = character
	p.system = system
	p.readErr = ""

	var all []Sighting
	var failures []string
	for _, command := range []string{"list_nearby", "list_visible_structures"} {
		resp, err := p.caller.Call(ctx, character, command, nil)
		if err != nil {
			log.Printf("ERROR sitrep prefill %s: %v", command, err)
			failures = append(failures, fmt.Sprintf("%s: %v", command, err))
			continue
		}
		rows := ParseSightings(command, resp)
		if len(rows) == 0 && len(resp) > 0 {
			log.Printf("WARN sitrep prefill %s: no sightings parsed; response fields=%v", command, fieldNames(resp))
		}
		all = append(all, rows...)
	}
	if len(failures) > 0 {
		p.readErr = strings.Join(failures, "; ")
	}
	sort.SliceStable(all, func(i, j int) bool { return distanceLess(all[i], all[j]) })
	if len(all) > maxSightings {
		all = all[:maxSightings]
	}
	p.sightings = all
}

func (p *Prefill) buildLocked(now time.Time) Suggestion {
	s := Suggestion{
		Available:     true,
		SystemName:    p.system,
		ObservedAtISO: now.UTC().Format("2006-01-02T15:04"),
		Sightings:     append([]Sighting(nil), p.sightings...),
		ReadAt:        p.lastRead.UTC().Format(time.RFC3339),
	}
	if len(p.sightings) == 0 && p.readErr != "" {
		s.Available = false
		s.Reason = "Could not read nearby objects: " + p.readErr
		return s
	}
	s.Fact = BuildFact(p.system, p.sightings)
	s.AssemblyID = singleAssemblyID(p.sightings)
	return s
}

// ParseSightings extracts sightings from a list_nearby / list_visible_structures response.
func ParseSightings(source string, resp map[string]any) []Sighting {
	var out []Sighting
	seen := map[string]bool{}
	for _, row := range findRows(resp) {
		m, ok := row.(map[string]any)
		if !ok || isOwn(m) {
			continue
		}
		s := Sighting{
			Source:    source,
			Name:      firstString(m, "name", "title", "label", "type_name", "type"),
			Kind:      firstString(m, "kind", "group", "category", "type_name", "type"),
			ItemID:    idString(m, "item_id", "ball_id", "id"),
			DistanceM: firstNumber(m, "distance_m", "distance", "metres", "meters"),
		}
		if s.Name == "" {
			continue
		}
		if s.Kind == s.Name {
			s.Kind = ""
		}
		key := source + "|" + s.ItemID + "|" + s.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return distanceLess(out[i], out[j]) })
	return out
}

func distanceLess(a, b Sighting) bool {
	if a.DistanceM == 0 || b.DistanceM == 0 {
		return a.DistanceM != 0 && b.DistanceM == 0
	}
	return a.DistanceM < b.DistanceM
}

func findRows(resp map[string]any) []any {
	for _, key := range []string{"nearby", "objects", "structures", "items", "results", "entries"} {
		if rows, ok := resp[key].([]any); ok {
			return rows
		}
	}
	var only []any
	count := 0
	for _, v := range resp {
		if rows, ok := v.([]any); ok {
			only = rows
			count++
		}
	}
	if count == 1 {
		return only
	}
	return nil
}

func isOwn(m map[string]any) bool {
	for _, key := range []string{"yours", "mine", "is_mine", "own", "owned"} {
		if v, ok := m[key].(bool); ok && v {
			return true
		}
	}
	return false
}

// BuildFact renders a short, editable description of what is nearby.
func BuildFact(system string, sightings []Sighting) string {
	if len(sightings) == 0 {
		return ""
	}
	where := "nearby"
	if system != "" {
		where = "in " + system
	}
	const shown = 5
	parts := make([]string, 0, shown)
	for i, s := range sightings {
		if i >= shown {
			break
		}
		parts = append(parts, describe(s))
	}
	text := fmt.Sprintf("Observed %d object(s) %s: %s", len(sightings), where, strings.Join(parts, "; "))
	if len(sightings) > shown {
		text += fmt.Sprintf("; +%d more", len(sightings)-shown)
	}
	return text + "."
}

func describe(s Sighting) string {
	detail := make([]string, 0, 2)
	if s.Kind != "" {
		detail = append(detail, s.Kind)
	}
	if s.DistanceM > 0 {
		detail = append(detail, formatDistance(s.DistanceM))
	}
	if len(detail) == 0 {
		return s.Name
	}
	return fmt.Sprintf("%s (%s)", s.Name, strings.Join(detail, ", "))
}

func formatDistance(m float64) string {
	if m >= 1000 {
		return fmt.Sprintf("%.1f km", m/1000)
	}
	return fmt.Sprintf("%.0f m", m)
}

// singleAssemblyID returns a Sui object id only when exactly one sighting carries one.
func singleAssemblyID(sightings []Sighting) string {
	found := ""
	for _, s := range sightings {
		if !suiObjectID.MatchString(s.ItemID) {
			continue
		}
		if found != "" {
			return ""
		}
		found = s.ItemID
	}
	return found
}

func fieldNames(m map[string]any) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func idString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case json.Number:
			return v.String()
		}
	}
	return ""
}

func firstNumber(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return f
			}
		}
	}
	return 0
}
