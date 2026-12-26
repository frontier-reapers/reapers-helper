package industry

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

const (
	scanInterval   = 5 * time.Minute
	metadataTTL    = time.Hour
	maxTypeLookups = 32
	maxFacilities  = 16
	maxBatches     = 10
)

// Submit sends a bounded batch of allowlisted records to one catalog endpoint.
type Submit func(context.Context, string, []json.RawMessage) error

type cachedType struct {
	info    typeInfo
	expires time.Time
}

// Reporter runs as a best-effort phase of the existing sync pass. Only that
// serial sync pass calls Poll; catalog failures never count against map/mining.
type Reporter struct {
	next     time.Time
	failures int
	sent     map[key][32]byte
	types    map[int64]cachedType
}

// Poll returns the count acknowledged by Arsenal, not the count of new inserts.
func (r *Reporter) Poll(ctx context.Context, now time.Time, caller ghost.Caller, char string, submit Submit) int {
	if submit == nil || now.Before(r.next) || ctx.Err() != nil {
		return 0
	}
	if r.sent == nil {
		r.sent = make(map[key][32]byte)
		r.types = make(map[int64]cachedType)
	}
	ctxScan, cancelScan := context.WithTimeout(ctx, 20*time.Second)
	records, readErr := r.collect(ctxScan, now, caller, char)
	scanExpired := ctxScan.Err() != nil
	cancelScan()
	ctxSend, cancelSend := context.WithTimeout(ctx, 10*time.Second)
	defer cancelSend()
	count, sendErr := r.upload(ctxSend, records, submit)
	if ctx.Err() != nil {
		return count
	}
	if readErr != nil || sendErr != nil || scanExpired {
		// At the failure ceiling the circuit is open for 40 minutes; the
		// next eligible pass is a single probe and success resets it.
		r.failures = min(r.failures+1, 4)
		delay := scanInterval << uint(r.failures-1)
		r.next = now.Add(delay)
		// Never log GhostProtocol payloads, response bodies, or private selectors.
		log.Printf("INFO Industry catalog paused for %s after collection or upload failure", delay)
	} else {
		r.failures = 0
		r.next = now.Add(scanInterval)
	}
	return count
}

var errCollection = errors.New("industry catalog collection incomplete")

func (r *Reporter) collect(ctx context.Context, now time.Time, caller ghost.Caller, char string) ([]record, error) {
	facilities, err := caller.Call(ctx, char, "list_industry", nil)
	if err != nil {
		return nil, errCollection
	}
	modules, ok := facilities["modules"].([]any)
	if !ok {
		return nil, errCollection
	}
	var failures bool
	lookups := 0
	lookup := func(id int64) (typeInfo, bool) {
		if hit, ok := r.types[id]; ok && now.Before(hit.expires) {
			return hit.info, hit.info.ID != 0
		}
		if lookups >= maxTypeLookups || ctx.Err() != nil {
			return typeInfo{}, false
		}
		lookups++
		raw, err := caller.Call(ctx, char, "show_info", map[string]any{"type_id": id})
		if err != nil {
			failures = true
			return typeInfo{}, false
		}
		info := readType(raw, id)
		r.types[id] = cachedType{info, now.Add(metadataTTL)}
		return info, info.ID != 0
	}
	for id, v := range r.types {
		if !now.Before(v.expires) {
			delete(r.types, id)
		}
	}

	var schemas []schema
	seenModules := make(map[uint64]bool)
	for _, entry := range modules {
		if len(seenModules) >= maxFacilities || ctx.Err() != nil {
			break
		}
		module, _ := entry.(map[string]any)
		instance := instanceID(module["module_id"])
		if instance == 0 || seenModules[instance] {
			continue
		}
		seenModules[instance] = true
		var name string
		// These are fixed starter facility labels. Never copy arbitrary display
		// names, which could identify a private structure or a renamed instance.
		switch module["name"] {
		case "Emergency Processor":
			name = "Emergency Processor"
		case "Emergency Printer":
			name = "Emergency Printer"
		default:
			// Resolve the public type of a facility. Instance Show Info (if needed)
			// supplies only its type ID; its displayed name and attributes are ignored.
			id := instanceID(module["type_id"])
			if id == 0 {
				raw, err := caller.Call(ctx, char, "show_info", map[string]any{"item_id": json.Number(strconv.FormatUint(instance, 10))})
				if err != nil {
					failures = true
					continue
				}
				id = instanceID(raw["type_id"])
			}
			if id > 0 && id <= maxCatalogNumber {
				if info, ok := lookup(int64(id)); ok {
					name = info.Name
				}
			}
		}
		if name == "" {
			continue
		}
		raw, err := caller.Call(ctx, char, "list_recipes", map[string]any{"module_id": json.Number(strconv.FormatUint(instance, 10))})
		if err != nil {
			failures = true
			continue
		}
		recipes, ok := raw["recipes"].([]any)
		if !ok {
			failures = true
			continue
		}
		for _, value := range recipes {
			var row recipeRow
			if decode(value, &row) {
				if s, ok := row.public(name); ok {
					schemas = append(schemas, s)
				}
			}
		}
	}

	// An ID can appear at several facilities. Prefer the same facility regardless
	// of instance ID or source ordering; Arsenal only accepts one row per ID.
	slices.SortStableFunc(schemas, func(a, b schema) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		if a.Facility < b.Facility {
			return -1
		}
		if a.Facility > b.Facility {
			return 1
		}
		return 0
	})
	var records []record
	materialIDs := map[int64]bool{}
	oreIDs := map[int64]bool{}
	var lastID int64
	for _, s := range schemas {
		if s.ID == lastID {
			continue
		}
		lastID = s.ID
		add(&records, "schemas", s.ID, s)
		if id := s.oreInput(); id != 0 && !oreIDs[id] {
			if info, ok := lookup(id); ok {
				if o, ok := s.makeOre(info); ok {
					add(&records, "ores", id, o)
					oreIDs[id] = true
				}
			}
		}
		for _, in := range s.Inputs {
			if in.TypeID != nil && in.Unit == "kg" {
				materialIDs[*in.TypeID] = true
			}
			for _, q := range in.Qualifying {
				materialIDs[q.TypeID] = true
			}
		}
		for _, out := range s.Outputs {
			if out.TypeID != nil && out.Unit == "kg" {
				materialIDs[*out.TypeID] = true
			}
		}
	}
	ids := make([]int64, 0, len(materialIDs))
	for id := range materialIDs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if info, ok := lookup(id); ok {
			add(&records, "materials", id, info.material)
		}
	}
	if failures {
		return records, errCollection
	}
	return records, nil
}

func instanceID(raw any) uint64 {
	var s string
	switch v := raw.(type) {
	case json.Number:
		s = string(v)
	case string:
		s = v
	case float64:
		if v > 0 && v < 1<<53 && v == float64(uint64(v)) {
			return uint64(v)
		}
	case int:
		if v > 0 {
			return uint64(v)
		}
	case int64:
		if v > 0 {
			return uint64(v)
		}
	}
	id, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func readType(raw map[string]any, id int64) typeInfo {
	if instanceID(raw["type_id"]) != uint64(id) || raw["item_id"] != nil {
		return typeInfo{}
	}
	name, nameOK := raw["title"].(string)
	description, descOK := raw["description"].(string)
	if !nameOK || !descOK || !text(name, 4000, false) || !text(description, 4000, true) {
		return typeInfo{}
	}
	result := typeInfo{material: material{ID: id, Name: name, Description: description}}
	for _, value := range rows(raw["attributes"]) {
		attr, _ := value.(map[string]any)
		switch instanceID(attr["attribute_id"]) {
		case 4, 161:
			var n *float64
			if decode(attr["raw"], &n) && number(n) {
				if instanceID(attr["attribute_id"]) == 4 {
					result.Mass = n
				} else {
					result.Volume = n
				}
			}
		case 790:
			result.Skill, _ = attr["value"].(string)
		}
	}
	return result
}

func (r *Reporter) upload(ctx context.Context, records []record, submit Submit) (int, error) {
	count, batches := 0, 0
	for _, kind := range []string{"schemas", "ores", "materials"} {
		batch := make([]json.RawMessage, 0, 50)
		pending := make([]record, 0, 50)
		size := len(`{"records":[]}`)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := submit(ctx, kind, batch); err != nil {
				return err
			}
			count += len(batch)
			batches++
			for _, rec := range pending {
				r.sent[rec.key] = rec.hash
			}
			batch, pending = batch[:0], pending[:0]
			size = len(`{"records":[]}`)
			return nil
		}
		for _, rec := range records {
			if rec.kind != kind || r.sent[rec.key] == rec.hash {
				continue
			}
			if len(batch) == 50 || size+1+len(rec.body) > 65536 {
				if err := flush(); err != nil {
					return count, err
				}
				if batches == maxBatches {
					return count, nil
				}
			}
			size += len(rec.body)
			if len(batch) > 0 {
				size++
			}
			batch = append(batch, rec.body)
			pending = append(pending, rec)
		}
		if err := flush(); err != nil {
			return count, err
		}
		if batches == maxBatches {
			break
		}
	}
	return count, nil
}
