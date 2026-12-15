// Package fitting maps read-only GhostProtocol ship/section/module telemetry
// onto Reapers Arsenal's v2 assembly fitting payload where documented fields exist,
// and reports clear deferred diagnostics where client geometry cannot be mapped.
package fitting

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Scetrov/reapers-helper/internal/arsenal"
	"github.com/Scetrov/reapers-helper/internal/ghost"
)

const (
	SchemaVersion = 2
	DefaultBuild  = "3836092"
)

// SupportedAssemblyIDs matches shared/fitting-contracts.ts ALLOWED_FITTING_ASSEMBLY_IDS.
var SupportedAssemblyIDs = map[string]string{
	"2":  "Respawn",
	"16": "Reiver",
	"38": "Utility Root 02",
	"39": "Utility Root 02 (Variant)",
}

// Inspection summarizes what Reapers Helper could read from the current ship
// and whether it can be submitted directly to POST /api/fittings.
type Inspection struct {
	ShipName       string                  `json:"shipName"`
	ShipType       string                  `json:"shipType"`
	AssemblyID     string                  `json:"assemblyId"`
	AssemblyName   string                  `json:"assemblyName"`
	SectionCount   int                     `json:"sectionCount"`
	ModuleCount    int                     `json:"moduleCount"`
	MappedItems    []arsenal.FittingItem   `json:"mappedItems"`
	SkippedModules []string                `json:"skippedModules,omitempty"`
	CanSubmit      bool                    `json:"canSubmit"`
	DeferredReason string                  `json:"deferredReason,omitempty"`
	Payload        *arsenal.FittingPayload `json:"payload,omitempty"`
}

// BuildFromSnapshot maps a GhostProtocol ship snapshot onto a Reapers Arsenal v2 fitting payload.
// If optional assemblyOverride is provided (one of "2", "16", "38", "39"), it overrides detected assemblyId.
func BuildFromSnapshot(snap *ghost.ShipSnapshot, name, notes, assemblyOverride string) Inspection {
	out := Inspection{}
	if snap == nil {
		out.DeferredReason = "No ship telemetry available from GhostProtocol."
		return out
	}

	out.ShipName = firstString(snap.ShipState, "name", "ship_name", "type_name")
	out.ShipType = firstString(snap.ShipState, "type_name", "ship_type", "hull")
	out.AssemblyID = strings.TrimSpace(assemblyOverride)
	if out.AssemblyID == "" {
		out.AssemblyID = firstString(snap.Sections, "assembly_id", "template_id")
	}
	if out.AssemblyID == "" {
		out.AssemblyID = firstString(snap.ShipState, "assembly_id", "template_id")
	}

	sections := extractSlice(snap.Sections, "sections")
	out.SectionCount = len(sections)

	modules := extractSlice(snap.Modules, "modules")
	out.ModuleCount = len(modules)

	assemblyName := SupportedAssemblyIDs[out.AssemblyID]
	if assemblyName == "" {
		assemblyName = firstString(snap.Sections, "assembly_name", "name")
	}
	if assemblyName == "" {
		assemblyName = out.ShipType
	}
	out.AssemblyName = assemblyName

	var items []arsenal.FittingItem
	for idx, mod := range modules {
		item, reason := mapModule(idx, mod)
		if reason != "" {
			out.SkippedModules = append(out.SkippedModules, reason)
			continue
		}
		items = append(items, item)
	}
	out.MappedItems = items

	if _, supported := SupportedAssemblyIDs[out.AssemblyID]; !supported {
		out.DeferredReason = fmt.Sprintf(
			"Current ship assembly (%q) does not report a supported Reapers Arsenal v2 template ID (2, 16, 38, 39). Select a supported template if applicable, or defer until GhostProtocol exposes template IDs.",
			out.AssemblyID,
		)
		return out
	}

	if len(items) == 0 {
		out.DeferredReason = "No fitted modules exposed placement cell/point coordinates in GhostProtocol telemetry (deferred until placement coordinates are documented)."
		return out
	}

	fitName := strings.TrimSpace(name)
	if fitName == "" {
		if out.ShipName != "" {
			fitName = out.ShipName
		} else {
			fitName = out.AssemblyName + " Fit"
		}
	}
	if len(fitName) > 80 {
		fitName = fitName[:80]
	}

	var notesPtr *string
	if trimmed := strings.TrimSpace(notes); trimmed != "" {
		if len(trimmed) > 500 {
			trimmed = trimmed[:500]
		}
		notesPtr = &trimmed
	}

	out.CanSubmit = true
	out.Payload = &arsenal.FittingPayload{
		Name:          fitName,
		Notes:         notesPtr,
		AssemblyID:    out.AssemblyID,
		AssemblyName:  out.AssemblyName,
		SchemaVersion: SchemaVersion,
		SourceBuild:   DefaultBuild,
		Items:         items,
	}
	return out
}

func mapModule(idx int, mod map[string]any) (arsenal.FittingItem, string) {
	typeID := intVal(mod["type_id"])
	if typeID <= 0 {
		typeID = intVal(mod["typeId"])
	}
	modName := firstString(mod, "type_name", "name", "module_name")
	if modName == "" {
		modName = fmt.Sprintf("module-%d", typeID)
	}
	if typeID <= 0 {
		return arsenal.FittingItem{}, fmt.Sprintf("%s: missing type_id", modName)
	}

	itemID := firstString(mod, "module_id", "item_id", "id")
	if itemID == "" {
		itemID = fmt.Sprintf("gp-mod-%d", idx+1)
	}
	sectionID := firstString(mod, "section_id", "sectionId")
	if sectionID == "" {
		sectionID = "0"
	}

	placement := strings.ToLower(firstString(mod, "placement", "kind", "mount"))
	point := firstString(mod, "point", "mount_point", "exterior_point")

	if placement == "exterior" || point != "" {
		if point == "" {
			return arsenal.FittingItem{}, fmt.Sprintf("%s: exterior module missing mount point", modName)
		}
		return arsenal.FittingItem{
			ID:        itemID,
			Kind:      "exterior",
			TypeID:    typeID,
			Name:      modName,
			SectionID: sectionID,
			Point:     point,
		}, ""
	}

	pos, hasPos := vec3Int(mod["position"], mod["cell"])
	if !hasPos {
		return arsenal.FittingItem{}, fmt.Sprintf("%s: interior module missing cell position", modName)
	}
	size, hasSize := vec3Int(mod["size"])
	if !hasSize {
		size = []int{1, 1, 1}
	}
	rot, hasRot := vec3Int(mod["rotation"])
	if !hasRot || !isValidAxisPermutation(rot) {
		rot = []int{0, 1, 2}
	}

	return arsenal.FittingItem{
		ID:        itemID,
		Kind:      "interior",
		TypeID:    typeID,
		Name:      modName,
		SectionID: sectionID,
		Rotation:  rot,
		Size:      size,
		Position:  pos,
	}, ""
}

func isValidAxisPermutation(v []int) bool {
	if len(v) != 3 {
		return false
	}
	seen := [3]bool{}
	for _, x := range v {
		if x < 0 || x > 2 || seen[x] {
			return false
		}
		seen[x] = true
	}
	return true
}

func extractSlice(m map[string]any, key string) []map[string]any {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, elem := range raw {
		if item, ok := elem.(map[string]any); ok {
			out = append(out, item)
		}
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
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
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			return strconv.Itoa(v)
		}
	}
	return ""
}

func intVal(v any) int {
	switch x := v.(type) {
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
	return 0
}

func vec3Int(candidates ...any) ([]int, bool) {
	for _, c := range candidates {
		slice, ok := c.([]any)
		if !ok || len(slice) != 3 {
			continue
		}
		out := make([]int, 3)
		valid := true
		for i, v := range slice {
			switch x := v.(type) {
			case int:
				out[i] = x
			case float64:
				out[i] = int(x)
			case json.Number:
				n, err := x.Int64()
				if err != nil {
					valid = false
					break
				}
				out[i] = int(n)
			default:
				valid = false
			}
		}
		if valid {
			return out, true
		}
	}
	return nil, false
}
