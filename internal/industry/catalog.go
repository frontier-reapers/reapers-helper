// Package industry projects read-only GhostProtocol responses onto Arsenal's public catalog contract.
package industry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

const maxCatalogNumber = 1e12

type item struct {
	Index  *float64 `json:"index"`
	Name   string   `json:"name"`
	TypeID *int64   `json:"typeId"`
	PerRun *float64 `json:"perRun"`
	Unit   string   `json:"unit"`
}

type qualifyingType struct {
	TypeID int64  `json:"typeId"`
	Name   string `json:"name"`
}

type input struct {
	item
	Volume     *float64         `json:"perRunM3,omitempty"`
	Traits     []string         `json:"traits,omitempty"`
	Qualifying []qualifyingType `json:"qualifyingTypes,omitempty"`
}

type schema struct {
	ID       int64    `json:"recipeId"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Facility string   `json:"facility"`
	Seconds  *float64 `json:"runSeconds"`
	MaxRuns  *float64 `json:"maxRuns"`
	Inputs   []input  `json:"inputs"`
	Outputs  []item   `json:"outputs"`
}

type material struct {
	ID          int64    `json:"typeId"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Mass        *float64 `json:"massKg"`
	Volume      *float64 `json:"volumeM3"`
}

type oreOutput struct {
	ID     int64   `json:"typeId"`
	Name   string  `json:"name"`
	PerRun float64 `json:"perRun"`
	Unit   string  `json:"unit"`
}

type ore struct {
	material
	Skill         string      `json:"reprocessingSkill"`
	RecipeID      int64       `json:"recipeId"`
	Seconds       float64     `json:"runSeconds"`
	MaxRuns       float64     `json:"maxRuns"`
	InputPerRun   float64     `json:"inputPerRun"`
	InputUnit     string      `json:"inputUnit"`
	TotalOutputKG float64     `json:"totalOutputKg"`
	Outputs       []oreOutput `json:"outputs"`
}

// catalogInt accepts JSON integers or exact integral JSON floats (e.g. 30.0)
// within int64 bounds because GhostProtocol serializes some IDs as floats.
type catalogInt int64

func (v *catalogInt) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("expected integer")
	}
	if i, err := strconv.ParseInt(string(trimmed), 10, 64); err == nil {
		*v = catalogInt(i)
		return nil
	}
	f, err := strconv.ParseFloat(string(trimmed), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return fmt.Errorf("expected integer")
	}
	if f < math.MinInt64 || f >= math.Exp2(63) {
		return fmt.Errorf("integer out of range")
	}
	*v = catalogInt(int64(f))
	return nil
}

func (v *catalogInt) int64Ptr() *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

// Wire rows name only the fields needed to build public records. In particular,
// no job, fitting, inventory, ownership or instance data can reach these DTOs.
type recipeRow struct {
	ID      catalogInt `json:"recipe_id"`
	Name    string     `json:"name"`
	Kind    string     `json:"kind"`
	Seconds *float64   `json:"run_seconds"`
	MaxRuns *float64   `json:"max_runs"`
	Inputs  []itemRow  `json:"inputs_per_run"`
	Outputs []itemRow  `json:"outputs_per_run"`
}

type itemRow struct {
	Index      *float64    `json:"index"`
	Name       string      `json:"name"`
	TypeID     *catalogInt `json:"type_id"`
	PerRun     *float64    `json:"per_run"`
	Unit       string      `json:"unit"`
	Volume     *float64    `json:"per_run_m3"`
	Traits     []string    `json:"traits"`
	Qualifying []struct {
		TypeID catalogInt `json:"type_id"`
		Name   string     `json:"type_name"`
	} `json:"qualifying_types"`
}

func (r itemRow) public() (item, bool) {
	typeID := r.TypeID.int64Ptr()
	return item{r.Index, r.Name, typeID, r.PerRun, r.Unit}, number(r.Index) && number(r.PerRun) && text(r.Name, 4000, false) && text(r.Unit, 4000, false) && (typeID == nil || catalogID(*typeID))
}

func (r recipeRow) public(facility string) (schema, bool) {
	id := int64(r.ID)
	if !catalogID(id) || !text(r.Name, 4000, false) || !text(facility, 4000, false) || (r.Kind != "print" && r.Kind != "refine") || !number(r.Seconds) || !number(r.MaxRuns) || r.Inputs == nil || r.Outputs == nil || len(r.Inputs) > 100 || len(r.Outputs) > 100 {
		return schema{}, false
	}
	s := schema{id, r.Name, r.Kind, facility, r.Seconds, r.MaxRuns, make([]input, 0, len(r.Inputs)), make([]item, 0, len(r.Outputs))}
	for _, row := range r.Inputs {
		public, ok := row.public()
		if !ok {
			return schema{}, false
		}
		in := input{item: public}
		if number(row.Volume) {
			in.Volume = row.Volume
		}
		if len(row.Traits) <= 100 {
			for _, trait := range row.Traits {
				if text(trait, 500, false) {
					in.Traits = append(in.Traits, trait)
				}
			}
		}
		if len(row.Qualifying) <= 100 {
			for _, q := range row.Qualifying {
				qid := int64(q.TypeID)
				if catalogID(qid) && text(q.Name, 4000, false) {
					in.Qualifying = append(in.Qualifying, qualifyingType{qid, q.Name})
				}
			}
		}
		s.Inputs = append(s.Inputs, in)
	}
	for _, row := range r.Outputs {
		public, ok := row.public()
		if !ok {
			return schema{}, false
		}
		s.Outputs = append(s.Outputs, public)
	}
	return s, true
}

func (s schema) oreInput() int64 {
	if s.Kind != "refine" || len(s.Inputs) != 1 || len(s.Outputs) == 0 {
		return 0
	}
	in := s.Inputs[0]
	if in.TypeID == nil || in.Unit != "units" {
		return 0
	}
	for _, out := range s.Outputs {
		if out.TypeID == nil || out.Unit != "kg" {
			return 0
		}
	}
	return *in.TypeID
}

func (s schema) makeOre(m typeInfo) (ore, bool) {
	if m.ID != s.oreInput() || m.Mass == nil || m.Volume == nil || !text(m.Skill, 4000, false) {
		return ore{}, false
	}
	out := ore{material: m.material, Skill: m.Skill, RecipeID: s.ID, Seconds: *s.Seconds, MaxRuns: *s.MaxRuns, InputPerRun: *s.Inputs[0].PerRun, InputUnit: s.Inputs[0].Unit, Outputs: make([]oreOutput, 0, len(s.Outputs))}
	for _, i := range s.Outputs {
		out.Outputs = append(out.Outputs, oreOutput{*i.TypeID, i.Name, *i.PerRun, i.Unit})
		out.TotalOutputKG += *i.PerRun
	}
	return out, number(&out.TotalOutputKG)
}

type typeInfo struct {
	material
	Skill string
}

func catalogID(id int64) bool { return id > 0 && id <= maxCatalogNumber }
func number(n *float64) bool  { return n != nil && !math.IsNaN(*n) && *n >= 0 && *n <= maxCatalogNumber }
func text(s string, max int, emptyOK bool) bool {
	return (emptyOK || strings.TrimSpace(s) != "") && len(utf16.Encode([]rune(s))) <= max
}

func decode(v, out any) bool {
	raw, err := json.Marshal(v)
	return err == nil && json.Unmarshal(raw, out) == nil
}

func rows(v any) []any { list, _ := v.([]any); return list }

type key struct {
	kind string
	id   int64
}
type record struct {
	key
	body json.RawMessage
	hash [32]byte
}

func add(records *[]record, kind string, id int64, value any) {
	raw, err := json.Marshal(value)
	if err == nil && len(raw)+len(`{"records":[]}`) <= 65536 {
		*records = append(*records, record{key{kind, id}, raw, sha256.Sum256(raw)})
	}
}
