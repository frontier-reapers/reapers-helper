package industry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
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
		case "list_modules":
			return fixture(t, `{"modules":[]}`), nil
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
	if n, _, _, err := r.upload(t.Context(), records, submit); n != 102 || err != nil || calls != 6 {
		t.Fatalf("n=%d calls=%d err=%v", n, calls, err)
	}
}

func TestReporterLiveFiveFacilitiesAndNullDescription(t *testing.T) {
	now := time.Unix(20000, 0)
	var r Reporter
	var itemShowInfoCalls int
	ghostCaller := ghostFunc(func(command string, args map[string]any) (map[string]any, error) {
		switch command {
		case "list_industry":
			return fixture(t, `{"modules":[
				{"job":null,"kind":"processor","module_id":1000000000001,"name":"Emergency Processor","online":false},
				{"job":{"consumed":[{"quantity":114.44,"type_id":96709,"type_name":"Light Volatiles"}],"job_id":900001,"makes":[{"quantity":112.0,"type_id":98208,"type_name":"Coolant Gel"}],"recipe":"Coolant Gel","recipe_id":63,"runs":40.0,"runs_done":18.0,"runs_produced":null,"seconds_left":215.8,"started_by_you":true,"state":"running"},"kind":"printer","module_id":1000000000002,"name":"Emergency Printer","online":true},
				{"job":null,"kind":"printer","module_id":1000000000003,"name":"Assembler","online":false},
				{"job":{"consumed":[{"quantity":1.12,"type_id":96697,"type_name":"Organics"}],"job_id":900002,"makes":[{"quantity":1.008,"type_id":98207,"type_name":"Phase Carrier"}],"recipe":"Phase Carrier","recipe_id":62,"runs":10.0,"runs_done":10.0,"runs_produced":null,"seconds_left":0.0,"started_by_you":true,"state":"ready"},"kind":"printer","module_id":1000000000004,"name":"Printer","online":true},
				{"job":null,"kind":"processor","module_id":1000000000005,"name":"Matter Processor","online":false}
			]}`), nil
		case "list_modules":
			return fixture(t, `{"modules":[
				{"module_id":1000000000001,"type_id":95486,"type_name":"Emergency Processor"},
				{"module_id":1000000000002,"type_id":95302,"type_name":"Emergency Printer"},
				{"module_id":1000000000003,"type_id":99663,"type_name":"Emergency Assembler"},
				{"module_id":1000000000004,"type_id":99501,"type_name":"Structure Printer"},
				{"module_id":1000000000005,"type_id":99502,"type_name":"Matter Processor"}
			]}`), nil
		case "list_recipes":
			switch args["module_id"] {
			case json.Number("1000000000001"):
				return fixture(t, `{"module_id":1000000000001,"recipes":[
					{"inputs_per_run":[{"index":0,"name":"Fossilized Exotronics","per_run":1.0,"type_id":83818,"unit":"units","you_have":181.0}],
					 "kind":"refine","max_runs":5,"name":"Fossilized Exotronics",
					 "outputs_per_run":[
						{"index":0,"name":"Control Frame","per_run":10.0,"type_id":98376,"unit":"units"},
						{"index":1,"name":"Silica","per_run":0.448,"type_id":96713,"unit":"kg"},
						{"index":2,"name":"Copper","per_run":0.036,"type_id":96703,"unit":"kg"}
					 ],"recipe_id":130,"run_seconds":60.0,"runs_covered":5}
				]}`), nil
			case json.Number("1000000000002"):
				return fixture(t, `{"module_id":1000000000002,"recipes":[
					{"inputs_per_run":[
						{"index":0,"name":"Propellant Grain","per_run":54.0,"type_id":98217,"unit":"units","you_have":96.0},
						{"index":1,"name":"Any item carrying: Melt Containment","per_run":11480.0,
						 "qualifying_types":[
							{"type_id":96702,"type_name":"Chromite-spinel"},
							{"type_id":96711,"type_name":"Olivine"},
							{"type_id":96713,"type_name":"Silica"},
							{"type_id":97996,"type_name":"Pyroxene"}
						 ],"traits":["Melt Containment"],"type_id":null,"unit":"kg","you_have":0}
					 ],"kind":"print","max_runs":5,"name":"Fusion Head",
					 "outputs_per_run":[{"index":0,"name":"Fusion Head","per_run":1.0,"type_id":98175,"unit":"units"}],
					 "recipe_id":30,"run_seconds":148.0,"runs_covered":0},
					{"inputs_per_run":[
						{"index":0,"name":"Magnet","per_run":284.0,"type_id":98212,"unit":"units","you_have":3.0},
						{"index":1,"name":"Conductor Winding","per_run":284.0,"type_id":98211,"unit":"units","you_have":12.0}
					 ],"kind":"print","max_runs":5,"name":"Arc Shroud",
					 "outputs_per_run":[{"index":0,"name":"Arc Shroud","per_run":1.0,"type_id":98177,"unit":"units"}],
					 "recipe_id":32,"run_seconds":157.0,"runs_covered":0}
				]}`), nil
			case json.Number("1000000000003"):
				return fixture(t, `{"module_id":1000000000003,"recipes":[
					{"inputs_per_run":[{"index":0,"name":"Silica","per_run":10.0,"type_id":96713,"unit":"kg"}],
					 "kind":"print","max_runs":1,"name":"Assembly Section",
					 "outputs_per_run":[{"index":0,"name":"Section","per_run":1.0,"type_id":99225,"unit":"units"}],
					 "recipe_id":292.0,"run_seconds":9.0,"runs_covered":0}
				]}`), nil
			case json.Number("1000000000004"):
				return fixture(t, `{"module_id":1000000000004,"recipes":[
					{"inputs_per_run":[{"index":0,"name":"Organics","per_run":1.0,"type_id":96697.0,"unit":"kg"}],
					 "kind":"print","max_runs":10,"name":"Phase Carrier",
					 "outputs_per_run":[{"index":0,"name":"Phase Carrier","per_run":1.0,"type_id":98207,"unit":"units"}],
					 "recipe_id":62.0,"run_seconds":10.0,"runs_covered":1}
				]}`), nil
			case json.Number("1000000000005"):
				return fixture(t, `{"module_id":1000000000005,"recipes":[
					{"inputs_per_run":[{"index":0,"name":"Shroud","per_run":1.0,"type_id":98013,"unit":"kg"}],
					 "kind":"refine","max_runs":5,"name":"Shroud Refine",
					 "outputs_per_run":[{"index":0,"name":"Copper","per_run":2.0,"type_id":96703,"unit":"kg"}],
					 "recipe_id":400,"run_seconds":5.0,"runs_covered":0}
				]}`), nil
			}
		case "show_info":
			if args["item_id"] != nil {
				itemShowInfoCalls++
				t.Fatalf("unexpected show_info(item_id) when list_modules supplied type_id: %v", args)
			}
			switch args["type_id"] {
			case int64(99663):
				return fixture(t, `{"type_id":99663,"item_id":0,"title":"Emergency Assembler","description":null,"attributes":[]}`), nil
			case int64(99501):
				return fixture(t, `{"type_id":99501,"title":"Structure Printer","attributes":[]}`), nil
			case int64(99502):
				return fixture(t, `{"type_id":99502,"item_id":null,"title":"Matter Processor","description":"Refines matter","attributes":[]}`), nil
			case int64(98013):
				return fixture(t, `{"type_id":98013,"item_id":0,"title":"Magnetic Confinement Shroud","description":null,"attributes":[]}`), nil
			case int64(96697), int64(96702), int64(96703), int64(96711), int64(96713), int64(97996):
				return fixture(t, fmt.Sprintf(`{"type_id":%d,"item_id":null,"title":"Mat %d","description":"","attributes":[]}`, args["type_id"], args["type_id"])), nil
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
		received[kind] += string(b)
		return nil
	}
	n := r.Poll(t.Context(), now, ghostCaller, "Scetrov", submit)
	if itemShowInfoCalls != 0 {
		t.Fatalf("expected 0 show_info(item_id) calls, got %d", itemShowInfoCalls)
	}
	if n != 13 {
		t.Fatalf("expected 13 records (6 schemas + 7 materials), got %d: %v", n, received)
	}
	for _, want := range []string{
		`"recipeId":30`, `"recipeId":32`, `"recipeId":62`, `"recipeId":130`, `"recipeId":292`, `"recipeId":400`,
		`"facility":"Emergency Assembler"`, `"facility":"Structure Printer"`, `"facility":"Matter Processor"`,
		`"facility":"Emergency Printer"`, `"facility":"Emergency Processor"`,
	} {
		if !strings.Contains(received["schemas"], want) {
			t.Errorf("schemas missing %s: %s", want, received["schemas"])
		}
	}
	if !strings.Contains(received["materials"], `"typeId":98013`) {
		t.Errorf("materials missing 98013 with null description / item_id=0: %s", received["materials"])
	}
	for _, body := range received {
		for _, private := range []string{"you_have", "runs_covered", "job_id", "900001", "900002", "1000000000001", "started_by_you"} {
			if strings.Contains(body, private) {
				t.Errorf("private value %q leaked in %s", private, body)
			}
		}
	}
}

func TestReporterCachesGameErrorTypeLookupAndLogsSafeDiagnostics(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	now := time.Unix(30000, 0)
	var r Reporter
	var matLookups int
	ghostErr := (*ghost.ProtocolError)(nil)
	ghostCaller := ghostFunc(func(command string, args map[string]any) (map[string]any, error) {
		switch command {
		case "list_industry":
			return fixture(t, `{"modules":[{"name":"Emergency Printer","module_id":1}]}`), nil
		case "list_recipes":
			return fixture(t, `{"recipes":[{"recipe_id":1,"name":"Print","kind":"print","run_seconds":1,"max_runs":1,"inputs_per_run":[{"index":0,"name":"Missing","per_run":1,"type_id":999,"unit":"kg"}],"outputs_per_run":[]}]}`), nil
		case "show_info":
			matLookups++
			if ghostErr != nil {
				return nil, ghostErr
			}
			return nil, &ghost.ProtocolError{Code: "game_error", Reason: "unknown_type", Err: errors.New("secret-ghost-detail")}
		}
		return nil, nil
	})
	okSubmit := func(context.Context, string, []json.RawMessage) error { return nil }

	// Permanent game_error is cached for metadataTTL and does not trigger backoff.
	if got := r.Poll(t.Context(), now, ghostCaller, "secret-char", okSubmit); got != 1 {
		t.Fatalf("expected schema upload despite game_error material lookup, got %d", got)
	}
	if r.failures != 0 || matLookups != 1 {
		t.Fatalf("expected failures=0 matLookups=1, got failures=%d matLookups=%d", r.failures, matLookups)
	}
	r.Poll(t.Context(), now.Add(scanInterval), ghostCaller, "secret-char", okSubmit)
	if matLookups != 1 || r.failures != 0 {
		t.Fatalf("expected game_error lookup to stay cached, got matLookups=%d failures=%d", matLookups, r.failures)
	}

	// Transient pipe timeout triggers backoff with safe diagnostic logging.
	var r2 Reporter
	ghostErr = &ghost.ProtocolError{Code: "pipe_error", Reason: "timeout", Err: errors.New("secret-pipe-detail")}
	r2.Poll(t.Context(), now, ghostCaller, "secret-char", okSubmit)
	if r2.failures != 1 {
		t.Fatalf("expected transient pipe_error to increment failures, got %d", r2.failures)
	}

	// Arsenal HTTP error triggers backoff and logs only status/code.
	var r3 Reporter
	ghostErr = nil
	badSubmit := func(context.Context, string, []json.RawMessage) error {
		return &arsenal.APIError{
			StatusCode:  400,
			Code:        "invalid_catalog_record",
			Raw:         "secret-body",
			RequestBody: "secret-req",
		}
	}
	r3.Poll(t.Context(), now, ghostCaller, "secret-char", badSubmit)
	if r3.failures != 1 {
		t.Fatalf("expected upload API error to increment failures, got %d", r3.failures)
	}

	logged := buf.String()
	for _, want := range []string{
		"phase=show_info_type reason=ghost:pipe_error:timeout",
		"phase=upload_schemas reason=http_400:invalid_catalog_record",
		"submitted 1 records (schemas=1 ores=0 materials=0 facilities=1/1 dropped=0)",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log missing %q:\n%s", want, logged)
		}
	}
	for _, forbidden := range []string{"secret-body", "secret-req", "secret-char", "secret-pipe-detail", "secret-ghost-detail"} {
		if strings.Contains(logged, forbidden) {
			t.Errorf("log leaked forbidden text %q:\n%s", forbidden, logged)
		}
	}
}
