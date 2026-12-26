package industry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type ghostFunc func(string, map[string]any) (map[string]any, error)

func (f ghostFunc) Call(_ context.Context, _ string, c string, args map[string]any) (map[string]any, error) {
	return f(c, args)
}

func fixture(t *testing.T, raw string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var out map[string]any
	if err := d.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReporterProjectsCatalogAndDeduplicatesPublicChanges(t *testing.T) {
	now := time.Unix(10000, 0)
	var r Reporter
	var stock = 123
	var runSeconds = 10
	ghost := ghostFunc(func(command string, args map[string]any) (map[string]any, error) {
		switch command {
		case "list_industry":
			return fixture(t, `{"modules":[{"name":"private-custom-name","module_id":9223372036854775809,"job":{"job_id":"private-job"}}]}`), nil
		case "list_recipes":
			if args["module_id"] != json.Number("9223372036854775809") {
				t.Fatalf("module selector lost precision: %v", args)
			}
			return fixture(t, fmt.Sprintf(`{"recipes":[
    {"recipe_id":1,"name":"Refine Ore","kind":"refine","max_runs":10,"run_seconds":%d,"runs_covered":88,
     "inputs_per_run":[{"index":0,"name":"Ore","per_run":1,"type_id":2,"unit":"units","you_have":%d,"inventory":{"owner":"private-owner"}}],
     "outputs_per_run":[{"index":0,"name":"Alloy","per_run":42,"type_id":3,"unit":"kg","owner":"private-owner"}]},
    {"recipe_id":4,"name":"Print Widget","kind":"print","max_runs":10,"run_seconds":15,
     "inputs_per_run":[{"index":0,"name":"Any Alloy","per_run":10,"type_id":null,"per_run_m3":2,"unit":"kg","you_have":%d,
      "traits":["Durable"],"qualifying_types":[{"type_id":3,"type_name":"Alloy","stack_id":"private-stack"}]}],
     "outputs_per_run":[{"index":0,"name":"Widget","per_run":1,"type_id":5,"unit":"units"}]},
    {"recipe_id":6,"name":"Malformed","kind":"print","inputs_per_run":[],"outputs_per_run":[]}
   ]}`, runSeconds, stock, stock)), nil
		case "show_info":
			if args["item_id"] != nil {
				return fixture(t, `{"title":"private-custom-name","type_id":100,"item_id":9223372036854775809}`), nil
			}
			switch args["type_id"] {
			case int64(100):
				return fixture(t, `{"type_id":100,"title":"Structure Processor","description":"Public facility"}`), nil
			case int64(2):
				return fixture(t, `{"type_id":2,"item_id":null,"title":"Ore","description":"Public ore","attributes":[{"attribute_id":161,"raw":1},{"attribute_id":4,"raw":80},{"attribute_id":790,"value":"Ore Processing"},{"attribute_id":999,"value":"private-attribute"}]}`), nil
			case int64(3):
				return fixture(t, `{"type_id":3,"item_id":null,"title":"Alloy","description":"Public material","attributes":[]}`), nil
			}
		}
		t.Fatalf("unexpected command or arguments: %s %v", command, args)
		return nil, nil
	})
	received := map[string]string{}
	submit := func(_ context.Context, kind string, records []json.RawMessage) error {
		b, err := json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		received[kind] = string(b)
		return nil
	}
	if n := r.Poll(t.Context(), now, ghost, "private-character", submit); n != 4 {
		t.Fatalf("expected four records, got %d: %v", n, received)
	}
	for _, body := range received {
		for _, s := range []string{"private-", "runs_covered", "you_have", "module_id", "9223372036854775809"} {
			if strings.Contains(body, s) {
				t.Errorf("private field/value %q in %s", s, body)
			}
		}
	}
	for kind, expected := range map[string][]string{
		"schemas":   {`"facility":"Structure Processor"`, `"typeId":null`, `"qualifyingTypes":[{"typeId":3,"name":"Alloy"}]`, `"perRunM3":2`},
		"ores":      {`"massKg":80`, `"volumeM3":1`, `"totalOutputKg":42`, `"reprocessingSkill":"Ore Processing"`},
		"materials": {`"typeId":3`, `"volumeM3":null`, `"massKg":null`},
	} {
		for _, v := range expected {
			if !strings.Contains(received[kind], v) {
				t.Errorf("%s missing %s: %s", kind, v, received[kind])
			}
		}
	}
	stock++
	if got := r.Poll(t.Context(), now.Add(scanInterval), ghost, "character", submit); got != 0 {
		t.Fatalf("private change caused %d resubmissions", got)
	}
	runSeconds++
	if got := r.Poll(t.Context(), now.Add(2*scanInterval), ghost, "character", submit); got != 2 {
		t.Fatalf("public change should resend schema and ore; got %d", got)
	}
}

func TestReporterBacksOffAndRetriesFailedBatch(t *testing.T) {
	now := time.Unix(0, 0)
	var r Reporter
	reads, attempts := 0, 0
	ghost := ghostFunc(func(cmd string, _ map[string]any) (map[string]any, error) {
		switch cmd {
		case "list_industry":
			reads++
			return fixture(t, `{"modules":[{"name":"Emergency Printer","module_id":1}]}`), nil
		case "list_recipes":
			return fixture(t, `{"recipes":[{"recipe_id":1,"name":"Print","kind":"print","run_seconds":1,"max_runs":1,"inputs_per_run":[],"outputs_per_run":[]}]}`), nil
		default:
			t.Fatal(cmd)
			return nil, nil
		}
	})
	submit := func(context.Context, string, []json.RawMessage) error {
		attempts++
		if attempts <= 2 {
			return errors.New("test failure")
		}
		return nil
	}
	for _, delta := range []time.Duration{0, scanInterval, 2 * scanInterval, 3 * scanInterval, 4 * scanInterval} {
		r.Poll(t.Context(), now.Add(delta), ghost, "char", submit)
	}
	if reads != 4 || attempts != 3 || r.failures != 0 {
		t.Fatalf("reads=%d attempts=%d failures=%d", reads, attempts, r.failures)
	}
}

func TestUploadBatchesMatchArsenalLimits(t *testing.T) {
	r := Reporter{sent: make(map[key][32]byte)}
	var records []record
	for i := range 52 {
		add(&records, "schemas", int64(i+1), map[string]any{"recipeId": i + 1})
	}
	for i := range 50 {
		add(&records, "materials", int64(i+1), map[string]any{"typeId": i + 1, "description": strings.Repeat("é", 2000)})
	}
	calls := 0
	submit := func(_ context.Context, _ string, records []json.RawMessage) error {
		calls++
		body, err := json.Marshal(map[string]any{"records": records})
		if err != nil || len(records) < 1 || len(records) > 50 || len(body) > 65536 {
			t.Fatalf("bad batch: %d records, %d bytes, %v", len(records), len(body), err)
		}
		return nil
	}
	if n, err := r.upload(t.Context(), records, submit); n != 102 || err != nil || calls != 6 {
		t.Fatalf("n=%d calls=%d err=%v", n, calls, err)
	}
}
