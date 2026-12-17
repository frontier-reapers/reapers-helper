package fitting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
)

// Content is the part of a fitting that identifies it: the hull layout and the
// placement of modules. Names, notes, build labels and per-session state
// (online flag, charge) are deliberately excluded so the same physical fit
// matches regardless of who saved it or how it was named.
type Content struct {
	AssemblyID    string
	SchemaVersion int
	Layout        *arsenal.FittingLayout
	Items         []arsenal.FittingItem
	Links         []arsenal.FittingModuleLink
}

// ContentFromPayload extracts Content from a submission payload.
func ContentFromPayload(p *arsenal.FittingPayload) Content {
	if p == nil {
		return Content{}
	}
	return Content{AssemblyID: p.AssemblyID, SchemaVersion: p.SchemaVersion, Layout: p.Layout, Items: p.Items, Links: p.Links}
}

// ContentFromDetail extracts Content from a saved fitting.
func ContentFromDetail(d *arsenal.FittingDetail) Content {
	if d == nil {
		return Content{}
	}
	return Content{AssemblyID: d.AssemblyID, SchemaVersion: d.SchemaVersion, Layout: d.Layout, Items: d.Items, Links: d.Links}
}

type canonicalItem struct {
	Kind         string `json:"k"`
	TypeID       int    `json:"t"`
	SectionID    string `json:"s"`
	Position     []int  `json:"p,omitempty"`
	Rotation     []int  `json:"r,omitempty"`
	Point        string `json:"pt,omitempty"`
	QuarterTurns *int   `json:"q,omitempty"`
	ConnectorID  *int   `json:"c,omitempty"`
}

func canonicalKey(it arsenal.FittingItem) canonicalItem {
	return canonicalItem{
		Kind: it.Kind, TypeID: it.TypeID, SectionID: it.SectionID, Position: it.Position,
		Rotation: it.Rotation, Point: it.Point, QuarterTurns: it.QuarterTurns, ConnectorID: it.ConnectorID,
	}
}

func keyString(c canonicalItem) string {
	raw, _ := json.Marshal(c)
	return string(raw)
}

// Fingerprint returns a stable SHA-256 identifying the fit's content.
func Fingerprint(c Content) string {
	itemKey := make(map[string]string, len(c.Items))
	keys := make([]string, 0, len(c.Items))
	for _, it := range c.Items {
		k := keyString(canonicalKey(it))
		itemKey[it.ID] = k
		keys = append(keys, k)
	}
	sort.Strings(keys)

	links := make([]string, 0, len(c.Links))
	for _, l := range c.Links {
		kind := -1
		if l.PortKind != nil {
			kind = *l.PortKind
		}
		links = append(links, fmt.Sprintf("%s>%s#%d", itemKey[l.OutputItemID], itemKey[l.InputItemID], kind))
	}
	sort.Strings(links)

	var b strings.Builder
	fmt.Fprintf(&b, "schema=%d\n", c.SchemaVersion)
	b.WriteString(layoutKey(c.Layout))
	b.WriteString("items:" + strings.Join(keys, "|") + "\n")
	b.WriteString("links:" + strings.Join(links, "|") + "\n")
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func layoutKey(l *arsenal.FittingLayout) string {
	if l == nil {
		return "layout:none\n"
	}
	secs := make([]string, 0, len(l.Sections))
	for _, s := range l.Sections {
		secs = append(secs, fmt.Sprintf("%s:%d:%t", s.ID, s.PartTypeID, s.Root))
	}
	sort.Strings(secs)
	conns := make([]string, 0, len(l.Connections))
	for _, c := range l.Connections {
		a := fmt.Sprintf("%s.%d", c.SectionA, c.ConnectorA)
		z := fmt.Sprintf("%s.%d", c.SectionB, c.ConnectorB)
		if z < a {
			a, z = z, a
		}
		conns = append(conns, fmt.Sprintf("%s-%s@%d", a, z, c.Rotation))
	}
	sort.Strings(conns)
	return "layout:" + strings.Join(secs, ",") + ";" + strings.Join(conns, ",") + "\n"
}

// Prefilter reports whether a saved fitting summary could possibly match content
// (same number of hull sections and modules per kind). The assembly id is not compared: fits saved from the web editor and from the helper label the same hull differently. It avoids
// downloading details for obviously different fits.
func Prefilter(s arsenal.SavedFittingSummary, p *arsenal.FittingPayload) bool {
	if p == nil {
		return false
	}
	interior, exterior, port := 0, 0, 0
	for _, it := range p.Items {
		switch it.Kind {
		case "interior":
			interior++
		case "exterior":
			exterior++
		default:
			port++
		}
	}
	if s.InteriorCount != interior || s.ExteriorCount != exterior || s.PortCount != port {
		return false
	}
	if s.SectionCount != nil && p.Layout != nil && *s.SectionCount != len(p.Layout.Sections) {
		return false
	}
	return true
}
