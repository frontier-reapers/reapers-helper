// Package fitting maps read-only GhostProtocol ship, section, module, and link telemetry
// onto Reapers Arsenal's composite v3 assembly fitting payload using the embedded
// Stillness static part and module catalog.
package fitting

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

const (
	SchemaVersion = 3
	DefaultBuild  = "3849587"
)

//go:embed catalog.json
var rawCatalogJSON []byte

// CatalogPartConnector describes a structural connector locator on a hull part.
type CatalogPartConnector struct {
	Kind     string     `json:"kind"`
	Position [3]float64 `json:"position"`
	Rotation [4]float64 `json:"rotation"`
}

// CatalogExteriorCell describes one exterior mount cell on a hull part.
type CatalogExteriorCell struct {
	Cell   [3]int `json:"cell"`
	Facing string `json:"facing"`
}

// CatalogPartType describes one hull section or adaptor from creation_parts.fsdbinary.
type CatalogPartType struct {
	Name          string                          `json:"name,omitempty"`
	Variant       string                          `json:"variant"`
	CellOrigin    [3]float64                      `json:"cellOrigin"`
	Cells         [][3]int                        `json:"cells"`
	ExteriorCells []CatalogExteriorCell           `json:"exteriorCells"`
	Connectors    map[string]CatalogPartConnector `json:"connectors"`
}

// CatalogModule describes a module definition from creation_modules.fsdbinary.
type CatalogModule struct {
	TypeID    int    `json:"typeId"`
	Name      string `json:"name,omitempty"`
	Behavior  string `json:"behavior"`
	System    string `json:"system"`
	Placement string `json:"placement"`
	Mount     string `json:"mount"`
	Size      [3]int `json:"size"` // [width, height, length]
}

// Catalog holds the embedded Stillness assembly static data.
type Catalog struct {
	SourceBuild    string                     `json:"sourceBuild"`
	CellSizeMetres int                        `json:"cellSizeMetres"`
	PartTypes      map[string]CatalogPartType `json:"partTypes"`
	Modules        []CatalogModule            `json:"modules"`
	moduleByTypeID map[int]CatalogModule
}

var (
	catalogOnce sync.Once
	cachedCat   Catalog
	catalogErr  error
)

// LoadCatalog parses and returns the embedded Stillness assembly catalog.
func LoadCatalog() (Catalog, error) {
	catalogOnce.Do(func() {
		if err := json.Unmarshal(rawCatalogJSON, &cachedCat); err != nil {
			catalogErr = err
			return
		}
		cachedCat.moduleByTypeID = make(map[int]CatalogModule, len(cachedCat.Modules))
		for _, mod := range cachedCat.Modules {
			cachedCat.moduleByTypeID[mod.TypeID] = mod
		}
	})
	return cachedCat, catalogErr
}

// RawCatalogJSON returns the embedded static catalog JSON bytes for the 3D preview UI.
func RawCatalogJSON() []byte {
	return rawCatalogJSON
}

// Inspection summarizes what Reapers Helper could read from the current ship
// and whether it can be submitted directly to POST /api/fittings.
type Inspection struct {
	ShipName       string                 `json:"shipName"`
	ShipType       string                 `json:"shipType"`
	AssemblyID     string                 `json:"assemblyId"`
	AssemblyName   string                 `json:"assemblyName"`
	SectionCount   int                    `json:"sectionCount"`
	ModuleCount    int                    `json:"moduleCount"`
	PortCount      int                    `json:"portCount"`
	LinkCount      int                    `json:"linkCount"`
	MappedItems    []arsenal.FittingItem  `json:"mappedItems"`
	SkippedModules []string               `json:"skippedModules,omitempty"`
	Layout         *arsenal.FittingLayout `json:"layout,omitempty"`
	CanSubmit      bool                   `json:"canSubmit"`
	DeferredReason string                 `json:"deferredReason,omitempty"`
	// Unsupported lists hull sections whose part type is not in the embedded Stillness catalog.
	Unsupported []string                 `json:"unsupported,omitempty"`
	ShowInfo    *arsenal.FittingShowInfo `json:"shipShowInfo,omitempty"`
	Payload     *arsenal.FittingPayload  `json:"payload,omitempty"`
}

// BuildFromSnapshot maps a GhostProtocol ship snapshot onto a composite Reapers Arsenal v3 fitting payload.
func BuildFromSnapshot(snap *ghost.ShipSnapshot, name, notes string) Inspection {
	return BuildFromSnapshotWithShowInfo(snap, nil, name, notes)
}

// BuildFromSnapshotWithShowInfo maps a GhostProtocol ship snapshot and optional Show Info
// snapshot onto a composite Reapers Arsenal v3 fitting payload.
func BuildFromSnapshotWithShowInfo(snap *ghost.ShipSnapshot, showInfo *ghost.ShowInfo, name, notes string) Inspection {
	out := Inspection{}
	if showInfo != nil {
		out.ShowInfo = mapShowInfo(showInfo)
	}
	if snap == nil {
		out.DeferredReason = "No ship telemetry available from GhostProtocol."
		return out
	}

	cat, err := LoadCatalog()
	if err != nil {
		out.DeferredReason = fmt.Sprintf("Failed to load embedded assembly catalog: %v", err)
		return out
	}

	out.ShipName = firstString(snap.ShipState, "ship_name", "name", "type_name")
	out.ShipType = firstString(snap.ShipState, "type_name", "ship_type", "hull")

	rawSections := extractSlice(snap.Sections, "sections")
	if len(rawSections) == 0 {
		out.DeferredReason = "No hull sections reported by GhostProtocol list_sections."
		return out
	}

	if unsupported := unsupportedSections(rawSections, cat); len(unsupported) > 0 {
		out.Unsupported = unsupported
		out.DeferredReason = "Unsupported hull/assembly: " + strings.Join(unsupported, ", ") + " is not in the Reapers Arsenal fitting catalog."
		return out
	}

	layout, runtimeToLocal, sectionNames, layoutErr := buildLayout(rawSections, cat)
	if layoutErr != nil {
		out.DeferredReason = layoutErr.Error()
		return out
	}
	out.Layout = layout
	out.SectionCount = len(layout.Sections)
	out.AssemblyID = "custom"
	out.AssemblyName = buildAssemblyName(sectionNames, out.ShipType)

	rawModules := extractSlice(snap.Modules, "modules")
	out.ModuleCount = len(rawModules)

	items := make([]arsenal.FittingItem, 0, len(rawModules))
	runtimeModuleToItemID := make(map[string]string, len(rawModules))
	portCount := 0
	for idx, mod := range rawModules {
		item, modRuntimeID, reason := mapModule(idx, mod, runtimeToLocal, cat)
		if reason != "" {
			out.SkippedModules = append(out.SkippedModules, reason)
			continue
		}
		if item.Kind == "port" {
			portCount++
		}
		if modRuntimeID != "" {
			runtimeModuleToItemID[modRuntimeID] = item.ID
		}
		items = append(items, item)
	}
	out.MappedItems = items
	out.PortCount = portCount

	if len(items) == 0 {
		out.DeferredReason = "No fitted modules could be mapped from GhostProtocol telemetry."
		return out
	}

	links := mapLinks(snap.Links, runtimeModuleToItemID)
	out.LinkCount = len(links)
	shipPowered := boolPtr(snap.Modules, "ship_powered")

	fitName := strings.TrimSpace(name)
	if fitName == "" {
		if out.ShipName != "" {
			fitName = out.ShipName
		} else {
			fitName = out.AssemblyName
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

	sourceBuild := cat.SourceBuild
	if sourceBuild == "" {
		sourceBuild = DefaultBuild
	}

	out.CanSubmit = true
	out.Payload = &arsenal.FittingPayload{
		Name:          fitName,
		Notes:         notesPtr,
		AssemblyID:    out.AssemblyID,
		AssemblyName:  out.AssemblyName,
		SchemaVersion: SchemaVersion,
		SourceBuild:   sourceBuild,
		Layout:        layout,
		Links:         links,
		ShipPowered:   shipPowered,
		ShipShowInfo:  out.ShowInfo,
		Items:         items,
	}
	return out
}

func mapShowInfo(in *ghost.ShowInfo) *arsenal.FittingShowInfo {
	if in == nil {
		return nil
	}
	attrs := make([]arsenal.FittingShowInfoAttribute, 0, len(in.Attributes))
	for _, a := range in.Attributes {
		var attrID *int
		if a.AttributeID != nil {
			v := *a.AttributeID
			attrID = &v
		}
		attrs = append(attrs, arsenal.FittingShowInfoAttribute{
			AttributeID: attrID,
			Name:        a.Name,
			Value:       a.Value,
		})
	}
	var itemID *string
	if in.ItemID != nil {
		v := *in.ItemID
		itemID = &v
	}
	return &arsenal.FittingShowInfo{
		Title:       in.Title,
		TypeID:      in.TypeID,
		ItemID:      itemID,
		Description: in.Description,
		Attributes:  attrs,
	}
}

func buildLayout(
	rawSections []map[string]any,
	cat Catalog,
) (*arsenal.FittingLayout, map[string]string, []string, error) {
	type parsedSec struct {
		runtimeID string
		partType  int
		root      bool
		name      string
		joints    []map[string]any
	}

	parsed := make([]parsedSec, 0, len(rawSections))
	byRuntimeID := make(map[string]parsedSec, len(rawSections))
	rootIdx := -1
	for i, s := range rawSections {
		rid := firstString(s, "section_id", "id")
		if rid == "" {
			rid = strconv.Itoa(i)
		}
		pid := intVal(s["type_id"])
		if pid <= 0 {
			pid = intVal(s["partTypeId"])
		}
		if pid <= 0 {
			return nil, nil, nil, fmt.Errorf("section %s missing type_id in list_sections", rid)
		}
		isRoot, _ := s["root"].(bool)
		if isRoot && rootIdx == -1 {
			rootIdx = len(parsed)
		}
		secName := firstString(s, "type_name", "name")
		if pt, ok := cat.PartTypes[strconv.Itoa(pid)]; ok && pt.Name != "" {
			secName = pt.Name
		}
		entry := parsedSec{
			runtimeID: rid,
			partType:  pid,
			root:      isRoot,
			name:      secName,
			joints:    extractSlice(s, "joints"),
		}
		parsed = append(parsed, entry)
		byRuntimeID[rid] = entry
	}
	if rootIdx < 0 {
		rootIdx = 0
	}

	// Deterministic BFS ordering starting at root section ("0").
	ordered := make([]parsedSec, 0, len(parsed))
	visited := make(map[string]bool, len(parsed))
	queue := []string{parsed[rootIdx].runtimeID}
	visited[parsed[rootIdx].runtimeID] = true
	for head := 0; head < len(queue); head++ {
		cur := byRuntimeID[queue[head]]
		ordered = append(ordered, cur)
		type neighbor struct {
			conn int
			rid  string
		}
		var nbrs []neighbor
		for _, j := range cur.joints {
			other := firstString(j, "section_id")
			if other != "" && !visited[other] {
				if _, exists := byRuntimeID[other]; exists {
					nbrs = append(nbrs, neighbor{conn: intVal(j["connector"]), rid: other})
				}
			}
		}
		sort.Slice(nbrs, func(i, j int) bool {
			if nbrs[i].conn != nbrs[j].conn {
				return nbrs[i].conn < nbrs[j].conn
			}
			return nbrs[i].rid < nbrs[j].rid
		})
		for _, n := range nbrs {
			if !visited[n.rid] {
				visited[n.rid] = true
				queue = append(queue, n.rid)
			}
		}
	}
	for _, s := range parsed {
		if !visited[s.runtimeID] {
			ordered = append(ordered, s)
		}
	}

	runtimeToLocal := make(map[string]string, len(ordered))
	sections := make([]arsenal.FittingLayoutSection, 0, len(ordered))
	names := make([]string, 0, len(ordered))
	for idx, s := range ordered {
		localID := strconv.Itoa(idx)
		runtimeToLocal[s.runtimeID] = localID
		sections = append(sections, arsenal.FittingLayoutSection{
			ID:         localID,
			PartTypeID: s.partType,
			Root:       idx == 0,
		})
		if s.name != "" {
			names = append(names, s.name)
		}
	}

	seenEdges := make(map[string]bool)
	var connections []arsenal.FittingLayoutConnection
	for _, s := range ordered {
		secA := runtimeToLocal[s.runtimeID]
		for _, j := range s.joints {
			otherRuntime := firstString(j, "section_id")
			secB, ok := runtimeToLocal[otherRuntime]
			if !ok || secA == secB {
				continue
			}
			connA := intVal(j["connector"])
			connB := intVal(j["their_connector"])
			if connA <= 0 || connB <= 0 {
				continue
			}
			aKey := fmt.Sprintf("%s:%d", secA, connA)
			bKey := fmt.Sprintf("%s:%d", secB, connB)
			edgeKey := aKey + "<->" + bKey
			if bKey < aKey {
				edgeKey = bKey + "<->" + aKey
			}
			if seenEdges[edgeKey] {
				continue
			}
			seenEdges[edgeKey] = true
			rot := normDeg(intVal(j["rotation"]))
			connections = append(connections, arsenal.FittingLayoutConnection{
				SectionA:   secA,
				ConnectorA: connA,
				SectionB:   secB,
				ConnectorB: connB,
				Rotation:   rot,
			})
		}
	}

	return &arsenal.FittingLayout{
		Sections:    sections,
		Connections: connections,
	}, runtimeToLocal, names, nil
}

func buildAssemblyName(sectionNames []string, fallback string) string {
	seen := make(map[string]bool, len(sectionNames))
	var unique []string
	for _, n := range sectionNames {
		if n != "" && !seen[n] {
			seen[n] = true
			unique = append(unique, n)
		}
	}
	joined := strings.Join(unique, " + ")
	if joined == "" {
		joined = strings.TrimSpace(fallback)
	}
	if joined == "" {
		joined = "Custom Assembly"
	}
	if len(joined) > 120 {
		joined = joined[:120]
	}
	return joined
}

func mapModule(
	idx int,
	mod map[string]any,
	runtimeToLocal map[string]string,
	cat Catalog,
) (arsenal.FittingItem, string, string) {
	typeID := intVal(mod["type_id"])
	if typeID <= 0 {
		typeID = intVal(mod["typeId"])
	}
	catMod, hasCatMod := cat.moduleByTypeID[typeID]
	modName := firstString(mod, "type_name", "name", "module_name")
	if modName == "" && hasCatMod && catMod.Name != "" {
		modName = catMod.Name
	}
	if modName == "" {
		modName = fmt.Sprintf("module-%d", typeID)
	}
	if typeID <= 0 {
		return arsenal.FittingItem{}, "", fmt.Sprintf("%s: missing type_id", modName)
	}

	runtimeModID := firstString(mod, "module_id", "item_id", "id")
	itemID := runtimeModID
	if itemID == "" {
		itemID = fmt.Sprintf("gp-mod-%d", idx+1)
	}

	placeMap, _ := mod["placement"].(map[string]any)
	rawSec := firstString(placeMap, "section_id", "sectionId")
	if rawSec == "" {
		rawSec = firstString(mod, "section_id", "sectionId")
	}
	sectionID, ok := runtimeToLocal[rawSec]
	if !ok {
		if rawSec == "" && len(runtimeToLocal) == 1 {
			sectionID = "0"
		} else {
			return arsenal.FittingItem{}, "", fmt.Sprintf("%s: unknown section_id %q", modName, rawSec)
		}
	}

	online := boolPtr(mod, "online")
	chargeTypeID := extractChargeTypeID(mod["charge"])

	// 1. Port-mounted modules (e.g. Docking Clamp).
	if portSlice := extractIntSlice(placeMap, "port"); len(portSlice) >= 2 && portSlice[1] > 0 {
		connID := portSlice[1]
		var pos []int
		if px, py, plvl, okPos := extractXYLevel(placeMap); okPos {
			pos = []int{px, plvl, py}
		}
		return arsenal.FittingItem{
			ID:           itemID,
			Kind:         "port",
			TypeID:       typeID,
			Name:         modName,
			SectionID:    sectionID,
			ConnectorID:  &connID,
			Position:     pos,
			Online:       online,
			ChargeTypeID: chargeTypeID,
		}, runtimeModID, ""
	}

	// 2. Exterior surface modules.
	rawFacing := firstString(placeMap, "facing")
	if rawFacing == "" {
		rawFacing = firstString(mod, "facing")
	}
	legacyPoint := firstString(mod, "point", "mount_point", "exterior_point")
	if rawFacing != "" || legacyPoint != "" {
		point := legacyPoint
		if point == "" {
			px, py, plvl, okPos := extractXYLevel(placeMap)
			if !okPos {
				return arsenal.FittingItem{}, "", fmt.Sprintf("%s: exterior module missing cell coordinates", modName)
			}
			point = fmt.Sprintf("%d,%d,%d:%s", px, plvl, py, normalizeFacing(rawFacing))
		}
		var qtPtr *int
		if qtVal, okQT := intValOK(placeMap, "quarter_turns"); okQT && qtVal >= 0 && qtVal <= 3 {
			qtPtr = &qtVal
		}
		return arsenal.FittingItem{
			ID:           itemID,
			Kind:         "exterior",
			TypeID:       typeID,
			Name:         modName,
			SectionID:    sectionID,
			Point:        point,
			QuarterTurns: qtPtr,
			Online:       online,
			ChargeTypeID: chargeTypeID,
		}, runtimeModID, ""
	}

	// 3. Interior modules (nested GhostProtocol placement or legacy position).
	baseSize := [3]int{1, 1, 1}
	if hasCatMod && catMod.Size[0] > 0 && catMod.Size[1] > 0 && catMod.Size[2] > 0 {
		baseSize = catMod.Size
	} else if legacySize, okSz := vec3Int(mod["size"]); okSz {
		baseSize = [3]int{legacySize[0], legacySize[1], legacySize[2]}
	}

	if px, py, plvl, okPos := extractXYLevel(placeMap); okPos {
		yaw := normDeg(intVal(placeMap["rotation"]))
		tipX := normDeg(intVal(placeMap["tip_x"]))
		tipY := normDeg(intVal(placeMap["tip_y"]))
		minPos, rotSize, axisPerm := resolveInteriorBounds(px, plvl, py, baseSize, yaw, tipX, tipY)
		return arsenal.FittingItem{
			ID:            itemID,
			Kind:          "interior",
			TypeID:        typeID,
			Name:          modName,
			SectionID:     sectionID,
			Rotation:      axisPerm,
			Size:          rotSize,
			Position:      minPos,
			GPAnchor:      []int{px, plvl, py},
			GPOrientation: &arsenal.FittingGpOrientation{Rotation: yaw, TipX: tipX, TipY: tipY},
			Online:        online,
			ChargeTypeID:  chargeTypeID,
		}, runtimeModID, ""
	}

	pos, hasPos := vec3Int(mod["position"], mod["cell"])
	if !hasPos {
		return arsenal.FittingItem{}, "", fmt.Sprintf("%s: interior module missing cell position", modName)
	}
	rot, hasRot := vec3Int(mod["rotation"])
	if !hasRot || !isValidAxisPermutation(rot) {
		rot = []int{0, 1, 2}
	}
	return arsenal.FittingItem{
		ID:           itemID,
		Kind:         "interior",
		TypeID:       typeID,
		Name:         modName,
		SectionID:    sectionID,
		Rotation:     rot,
		Size:         []int{baseSize[0], baseSize[1], baseSize[2]},
		Position:     pos,
		Online:       online,
		ChargeTypeID: chargeTypeID,
	}, runtimeModID, ""
}

// resolveInteriorBounds computes the Reapers Arsenal bounding box (position, size, AxisPermutation)
// from a GhostProtocol interior anchor (x, level, y) and Euler degrees (rotation, tip_x, tip_y).
// Verified across Cycle 8 templates and live Stillness telemetry:
// unrotated extents along (X, Y, Z) are (length=size[2], height=size[1], width=size[0])
// rotated by M = Ry(-rotation) * Rz(-tip_y) * Rx(-tip_x).
func resolveInteriorBounds(px, plvl, py int, size [3]int, yaw, tipX, tipY int) ([]int, []int, []int) {
	m := matMul(matMul(rotY(-yaw), rotZ(-tipY)), rotX(-tipX))
	extX, extY, extZ := size[2], size[1], size[0]

	minX, minY, minZ := px, plvl, py
	maxX, maxY, maxZ := px, plvl, py
	for ix := 0; ix < extX; ix++ {
		for iy := 0; iy < extY; iy++ {
			for iz := 0; iz < extZ; iz++ {
				dx, dy, dz := matVec(m, ix, iy, iz)
				cx, cy, cz := px+dx, plvl+dy, py+dz
				if cx < minX {
					minX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cz < minZ {
					minZ = cz
				}
				if cx > maxX {
					maxX = cx
				}
				if cy > maxY {
					maxY = cy
				}
				if cz > maxZ {
					maxZ = cz
				}
			}
		}
	}

	// Determine which index of size=[width, height, length] maps to each world axis (X, Y, Z).
	// Unrotated: X=e0->length(idx 2), Y=e1->height(idx 1), Z=e2->width(idx 0).
	perm := []int{2, 1, 0}
	basis := [3][3]int{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}
	for srcAxis := 0; srcAxis < 3; srcAxis++ {
		vx, vy, vz := matVec(m, basis[srcAxis][0], basis[srcAxis][1], basis[srcAxis][2])
		sizeIdx := 2 - srcAxis
		switch {
		case vx != 0:
			perm[0] = sizeIdx
		case vy != 0:
			perm[1] = sizeIdx
		case vz != 0:
			perm[2] = sizeIdx
		}
	}

	return []int{minX, minY, minZ}, []int{maxX - minX + 1, maxY - minY + 1, maxZ - minZ + 1}, perm
}

func mapLinks(rawLinks map[string]any, runtimeModuleToItemID map[string]string) []arsenal.FittingModuleLink {
	if rawLinks == nil {
		return nil
	}
	rows := extractSlice(rawLinks, "links")
	if len(rows) == 0 {
		return nil
	}
	var links []arsenal.FittingModuleLink
	for _, row := range rows {
		outRaw := firstString(row, "output_module_id", "source_module_id", "from_module_id", "output")
		inRaw := firstString(row, "input_module_id", "target_module_id", "to_module_id", "input")
		outID, okOut := runtimeModuleToItemID[outRaw]
		inID, okIn := runtimeModuleToItemID[inRaw]
		if !okOut || !okIn || outID == inID {
			continue
		}
		var pkPtr *int
		if pk, ok := intValOK(row, "port_kind"); ok && pk >= 0 {
			pkPtr = &pk
		} else if pk, ok := intValOK(row, "kind"); ok && pk >= 0 {
			pkPtr = &pk
		}
		links = append(links, arsenal.FittingModuleLink{
			OutputItemID: outID,
			InputItemID:  inID,
			PortKind:     pkPtr,
		})
	}
	return links
}

func normalizeFacing(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x+", "x_positive":
		return "x_positive"
	case "x-", "x_negative":
		return "x_negative"
	case "up", "y_positive":
		return "y_positive"
	case "down", "y_negative":
		return "y_negative"
	case "y+", "z_positive":
		return "z_positive"
	case "y-", "z_negative":
		return "z_negative"
	default:
		return strings.TrimSpace(raw)
	}
}

func normDeg(deg int) int {
	d := ((deg % 360) + 360) % 360
	switch d {
	case 0, 90, 180, 270:
		return d
	default:
		return 0
	}
}

func cosSin90(deg int) (int, int) {
	switch normDeg(deg) {
	case 90:
		return 0, 1
	case 180:
		return -1, 0
	case 270:
		return 0, -1
	default:
		return 1, 0
	}
}

func rotX(deg int) [3][3]int {
	c, s := cosSin90(deg)
	return [3][3]int{{1, 0, 0}, {0, c, -s}, {0, s, c}}
}

func rotY(deg int) [3][3]int {
	c, s := cosSin90(deg)
	return [3][3]int{{c, 0, s}, {0, 1, 0}, {-s, 0, c}}
}

func rotZ(deg int) [3][3]int {
	c, s := cosSin90(deg)
	return [3][3]int{{c, -s, 0}, {s, c, 0}, {0, 0, 1}}
}

func matMul(a, b [3][3]int) [3][3]int {
	var out [3][3]int
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			out[i][j] = a[i][0]*b[0][j] + a[i][1]*b[1][j] + a[i][2]*b[2][j]
		}
	}
	return out
}

func matVec(m [3][3]int, x, y, z int) (int, int, int) {
	return m[0][0]*x + m[0][1]*y + m[0][2]*z,
		m[1][0]*x + m[1][1]*y + m[1][2]*z,
		m[2][0]*x + m[2][1]*y + m[2][2]*z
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

func extractXYLevel(m map[string]any) (int, int, int, bool) {
	if m == nil {
		return 0, 0, 0, false
	}
	x, okX := intValOK(m, "x")
	y, okY := intValOK(m, "y")
	lvl, okL := intValOK(m, "level")
	if !okX || !okY || !okL {
		return 0, 0, 0, false
	}
	return x, y, lvl, true
}

func extractIntSlice(m map[string]any, key string) []int {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]int, 0, len(raw))
	for _, v := range raw {
		out = append(out, intVal(v))
	}
	return out
}

func extractChargeTypeID(v any) *int {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return nil
	}
	if tid := intVal(m["type_id"]); tid > 0 {
		return &tid
	}
	return nil
}

func boolPtr(m map[string]any, key string) *bool {
	if m == nil {
		return nil
	}
	b, ok := m[key].(bool)
	if !ok {
		return nil
	}
	return &b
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
		case int64:
			return strconv.FormatInt(v, 10)
		}
	}
	return ""
}

func intValOK(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, exists := m[key]
	if !exists || v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return int(i), true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return i, true
		}
	}
	return 0, false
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

// unsupportedSections lists hull sections whose part type the embedded catalog does not know.
func unsupportedSections(rawSections []map[string]any, cat Catalog) []string {
	var out []string
	seen := map[int]bool{}
	for _, s := range rawSections {
		pid := intVal(s["type_id"])
		if pid <= 0 {
			pid = intVal(s["partTypeId"])
		}
		if pid <= 0 || seen[pid] {
			continue
		}
		if _, ok := cat.PartTypes[strconv.Itoa(pid)]; ok {
			continue
		}
		seen[pid] = true
		name := firstString(s, "type_name", "name")
		if name == "" {
			name = "section"
		}
		out = append(out, fmt.Sprintf("%s (type %d)", name, pid))
	}
	return out
}
