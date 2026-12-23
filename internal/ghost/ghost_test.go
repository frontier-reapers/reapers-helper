package ghost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type stubRunner struct {
	fn func(name string, args []string, env []string, stdin []byte) ([]byte, []byte, error)
}

func (s stubRunner) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	return s.fn(name, args, nil, stdin)
}

func (s stubRunner) RunWithEnv(_ context.Context, name string, args []string, env []string, stdin []byte) ([]byte, []byte, error) {
	return s.fn(name, args, env, stdin)
}

func TestNewClientDefaultsAndWineOverride(t *testing.T) {
	var gotBin string
	var gotArgs []string
	runner := stubRunner{fn: func(name string, args []string, _ []string, _ []byte) ([]byte, []byte, error) {
		gotBin = name
		gotArgs = append([]string(nil), args...)
		for _, a := range args {
			if a == "list" {
				return []byte(`[{"character_id":"101","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
			}
		}
		return []byte(`{"ok":true}`), nil, nil
	}}

	c := NewClient(ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true}, "", "", runner)
	if err := c.Pair(context.Background(), "Reaper One"); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	joined := strings.Join(gotArgs, " ")
	if !strings.Contains(joined, "--program reapers-helper") || !strings.Contains(joined, "--scopes observe") {
		t.Fatalf("expected default reapers-helper/observe args, got %q", joined)
	}

	t.Setenv("REAPERS_HELPER_WINE", "/opt/wine-custom/bin/wine")
	wineClient := NewClient(ResolvedCLI{
		Path:       "/home/me/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe",
		Server:     "stillness",
		Exists:     true,
		UseWine:    true,
		WinePrefix: "/home/me/.wine",
	}, "", "", runner)
	if _, err := wineClient.ListClients(context.Background()); err != nil {
		t.Fatalf("ListClients: %v", err)
	}
	if gotBin != "/opt/wine-custom/bin/wine" {
		t.Fatalf("expected REAPERS_HELPER_WINE override, got %q", gotBin)
	}
}

func TestResolveWrappersDelegateToGoGhostProtocol(t *testing.T) {
	win := ResolveCLIWith("windows", "", "stillness", `C:\Users\me`, "", func(p string) bool {
		return strings.EqualFold(p, `C:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`)
	}, nil)
	if !win.Exists || win.Server != "stillness" {
		t.Fatalf("unexpected ResolveCLIWith result: %+v", win)
	}

	drives := ResolveCLIWithDrives("windows", "", "stillness", `C:\Users\me`, "", []string{"D:"}, func(p string) bool {
		return strings.EqualFold(p, `D:\Games\CCP\EVE Frontier\liminality\bin64\ghostprotocol.exe`)
	}, nil)
	if !drives.Exists || drives.Server != "liminality" {
		t.Fatalf("unexpected ResolveCLIWithDrives result: %+v", drives)
	}

	sibling, ok := ResolveCLIFromClientExeWith("windows", `E:\Custom\bin64\exefile.exe`, "stillness", func(p string) bool {
		return strings.EqualFold(p, `E:\Custom\bin64\ghostprotocol.exe`)
	})
	if !ok || !sibling.Exists || sibling.Path != `E:\Custom\bin64\ghostprotocol.exe` {
		t.Fatalf("unexpected ResolveCLIFromClientExeWith result: ok=%v cli=%+v", ok, sibling)
	}
}

type stubCaller struct {
	resp map[string]any
	err  error
}

func (s stubCaller) Call(context.Context, string, string, map[string]any) (map[string]any, error) {
	return s.resp, s.err
}

func TestParseAndListVisibleShips(t *testing.T) {
	ships := ParseVisibleShips(map[string]any{
		"ships": []any{
			map[string]any{"pilot_id": "101", "pilot_name": "Alpha", "distance": float64(4200), "npc": false, "iff": "friendly"},
			map[string]any{"pilot_id": "999", "pilot_name": "Rogue Drone", "npc": true},
			map[string]any{"name": "Unpiloted Wreck", "npc": false},
		},
	})
	if len(ships) != 1 || ships[0].PilotID != "101" || ships[0].PilotName != "Alpha" || ships[0].DistanceM != 4200 {
		t.Fatalf("unexpected parsed ships: %+v", ships)
	}

	empty, err := ListVisibleShips(context.Background(), stubCaller{err: context.DeadlineExceeded}, "Scetrov")
	if err == nil || len(empty) != 0 {
		t.Fatalf("expected deadline error propagated, got ships=%+v err=%v", empty, err)
	}

	transient, err := ListVisibleShips(context.Background(), stubCaller{err: errString("game_error: not_in_space")}, "Scetrov")
	if err != nil || len(transient) != 0 {
		t.Fatalf("expected not_in_space suppressed, got ships=%+v err=%v", transient, err)
	}

	// L4: Safe float64 vs json.Number ID parsing without 53-bit truncation.
	idShips := ParseVisibleShips(map[string]any{
		"ships": []any{
			map[string]any{"pilot_id": float64(9007199254740991), "pilot_name": "MaxSafe"},
			map[string]any{"pilot_id": float64(1 << 53), "pilot_name": "UnsafeFloatFallbackToName"},
			map[string]any{"pilot_id": float64(42.5), "pilot_name": "FractionalFallbackToName"},
			map[string]any{"pilot_id": json.Number("9007199254740999"), "pilot_name": "ExactJSONNumber"},
		},
	})
	if len(idShips) != 4 {
		t.Fatalf("expected 4 ships, got %d", len(idShips))
	}
	if idShips[0].PilotID != "9007199254740991" {
		t.Fatalf("expected exact 2^53-1 float64 ID, got %q", idShips[0].PilotID)
	}
	if idShips[1].PilotID != "" || idShips[2].PilotID != "" {
		t.Fatalf("expected unsafe/fractional float64 IDs dropped to empty string, got %q and %q", idShips[1].PilotID, idShips[2].PilotID)
	}
	if idShips[3].PilotID != "9007199254740999" {
		t.Fatalf("expected json.Number preserved verbatim, got %q", idShips[3].PilotID)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestClientStructuredPipeTimeoutError(t *testing.T) {
	t.Run("ok=false JSON response with pipe_error and reason=timeout", func(t *testing.T) {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return []byte(`{"ok":false,"error":"pipe_error","reason":"timeout"}`), nil, nil
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30000001")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=true, got false (err=%v)", err)
		}
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != "pipe_error" || pe.Reason != "timeout" {
			t.Fatalf("expected ProtocolError{pipe_error, timeout}, got %#v", pe)
		}
	})

	t.Run("non-zero CLI exit with nested details.reason JSON on stderr", func(t *testing.T) {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(`{"error":"pipe_error","details":{"reason":"timeout"}}`), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetMapInfo(context.Background(), "Reaper One", "30000001")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=true, got false (err=%v)", err)
		}
	})

	t.Run("pipe_error with different reason is not a pipe timeout", func(t *testing.T) {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return []byte(`{"ok":false,"error":"pipe_error","reason":"broken_pipe"}`), nil, nil
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30000001")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=false for broken_pipe, got true")
		}
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != "pipe_error" || pe.Reason != "broken_pipe" {
			t.Fatalf("expected ProtocolError{pipe_error, broken_pipe}, got %#v", pe)
		}
	})

	t.Run("non-zero CLI exit with data.code and data.detail.reason envelope on stderr", func(t *testing.T) {
		payload := `{"data":{"code":"pipe_error","detail":{"pid":3688,"reason":"timeout"}},"message":"pipe to client pid 3688 failed: no reply before the deadline"}`
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(payload), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.ListKillReports(context.Background(), "Reaper One", "kills")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=true, got false (err=%v)", err)
		}
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != "pipe_error" || pe.Reason != "timeout" {
			t.Fatalf("expected ProtocolError{pipe_error, timeout}, got %#v", pe)
		}
	})

	t.Run("non-zero CLI exit with data.code and data.detail.reason envelope on stdout", func(t *testing.T) {
		payload := `{"data":{"code":"pipe_error","detail":{"pid":3688,"reason":"timeout"}},"message":"pipe to client pid 3688 failed: no reply before the deadline"}`
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return []byte(payload), nil, errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.Call(context.Background(), "Reaper One", "list_game_messages", map[string]any{"limit": 200})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=true, got false (err=%v)", err)
		}
	})

	t.Run("human-readable error text mentioning pipe_error and timeout is not matched", func(t *testing.T) {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte("pipe_error: reason: timeout waiting for game client"), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30000001")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=false for unstructured text, got true (err=%v)", err)
		}
	})
}

func TestClientStructuredUnknownSystemError(t *testing.T) {
	t.Run("live unknown_system envelope on stderr", func(t *testing.T) {
		payload := `{"code":-32000,"data":{"code":"game_error","detail":{"reason":"unknown_system","solar_system_id":30019790}},"message":"The map shows nothing for that solar system: you have not visited it"}`
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(payload), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30019790")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !IsUnknownSystem(err) {
			t.Fatalf("expected IsUnknownSystem(err)=true, got false (err=%v)", err)
		}
		if IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout(err)=false, got true (err=%v)", err)
		}
		var pe *ProtocolError
		if !errors.As(err, &pe) || pe.Code != "game_error" || pe.Reason != "unknown_system" {
			t.Fatalf("expected ProtocolError{game_error, unknown_system}, got %#v", pe)
		}
	})

	t.Run("other game_error reason is not unknown_system", func(t *testing.T) {
		payload := `{"code":-32000,"data":{"code":"game_error","detail":{"reason":"no_ship"}},"message":"You have no ship: it was destroyed or never boarded"}`
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(payload), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30019790")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if IsUnknownSystem(err) {
			t.Fatalf("expected IsUnknownSystem(err)=false for no_ship, got true (err=%v)", err)
		}
	})

	t.Run("unstructured text mentioning game_error and unknown_system is not matched", func(t *testing.T) {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte("game_error: unknown_system"), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err := c.GetSystemMap(context.Background(), "Reaper One", "30019790")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if IsUnknownSystem(err) {
			t.Fatalf("expected IsUnknownSystem(err)=false for unstructured text, got true (err=%v)", err)
		}
	})
}

func TestListVisibleShipsClientUnavailableClassification(t *testing.T) {
	_, err := ListVisibleShips(context.Background(), stubCaller{
		err: &ProtocolError{Code: "client_not_found", Reason: "not_running"},
	}, "Scetrov")
	if !IsClientUnavailable(err) || !errors.Is(err, ErrClientUnavailable) {
		t.Fatalf("expected ErrClientUnavailable for structured client_not_found, got %v", err)
	}

	_, err = ListVisibleShips(context.Background(), stubCaller{
		err: errors.New("ghostprotocol call-json failed: exit status 1"),
	}, "Scetrov")
	if err == nil || IsClientUnavailable(err) {
		t.Fatalf("generic exit must not be classified as client unavailable, got %v", err)
	}

	for _, payload := range []string{
		`{"data":{"code":"pipe_error","detail":{"pid":3688,"reason":"not_found"}},"message":"pipe not found"}`,
		`{"data":{"code":"no_client","detail":{"reason":"not_running"}},"message":"no running client"}`,
	} {
		runner := stubRunner{fn: func(_ string, _ []string, _ []string, _ []byte) ([]byte, []byte, error) {
			return nil, []byte(payload), errors.New("exit status 1")
		}}
		c := NewClient(ResolvedCLI{Path: "/mock/gp", Exists: true}, "", "", runner)
		_, err = ListVisibleShips(context.Background(), c, "Scetrov")
		if !IsClientUnavailable(err) || !errors.Is(err, ErrClientUnavailable) {
			t.Fatalf("expected ErrClientUnavailable for envelope %s, got %v", payload, err)
		}
		if IsPipeTimeout(err) {
			t.Fatalf("expected IsPipeTimeout=false for envelope %s, got err=%v", payload, err)
		}
	}
}

type recordingCaller struct {
	gotCommand string
	gotArgs    map[string]any
	resp       map[string]any
	err        error
}

func (r *recordingCaller) Call(_ context.Context, _ string, command string, arguments map[string]any) (map[string]any, error) {
	r.gotCommand = command
	r.gotArgs = arguments
	return r.resp, r.err
}

func TestGetShipShowInfoUsesItemIDOnlyAndPreservesValues(t *testing.T) {
	caller := &recordingCaller{
		resp: map[string]any{
			"title":       "Assembly",
			"type_id":     json.Number("95968"),
			"item_id":     json.Number("18446744073709551615"),
			"description": "",
			"attributes": []any{
				map[string]any{"attribute_id": json.Number("5633"), "name": "Fuel Capacity", "value": "1,997.8 units"},
				map[string]any{"attribute_id": json.Number("11"), "name": "Power Grid", "value": "0.0 / 3.8 MW"},
				map[string]any{"attribute_id": json.Number("5763"), "name": "Conductance", "value": "0.6 MW/(K·t^(2/3))"},
				map[string]any{"attribute_id": json.Number("5640"), "name": "Warp Fuel Multiplier", "value": "-0.5 x"},
				map[string]any{"attribute_id": nil, "name": "Hull Class", "value": "Modular Assembly"},
			},
		},
	}

	shipState := map[string]any{
		"ship_item_id": json.Number("18446744073709551615"),
		"type_id":      json.Number("95968"),
	}
	info, err := GetShipShowInfo(context.Background(), caller, "Reaper One", shipState)
	if err != nil {
		t.Fatalf("GetShipShowInfo: %v", err)
	}
	if caller.gotCommand != "show_info" {
		t.Fatalf("command = %q, want show_info", caller.gotCommand)
	}
	if _, hasTypeID := caller.gotArgs["type_id"]; hasTypeID {
		t.Fatalf("must not pass type_id to show_info, got args=%v", caller.gotArgs)
	}
	gotArg, err := json.Marshal(caller.gotArgs)
	if err != nil || string(gotArg) != `{"item_id":18446744073709551615}` {
		t.Fatalf("show_info args JSON = %s (err=%v)", string(gotArg), err)
	}
	if info.Title != "Assembly" || info.TypeID != 95968 || info.Description != "" {
		t.Fatalf("unexpected header: %+v", info)
	}
	if info.ItemID == nil || *info.ItemID != "18446744073709551615" {
		t.Fatalf("itemId = %v, want 18446744073709551615", info.ItemID)
	}
	if len(info.Attributes) != 5 {
		t.Fatalf("got %d attributes, want 5: %+v", len(info.Attributes), info.Attributes)
	}
	if info.Attributes[1].Value != "0.0 / 3.8 MW" || info.Attributes[2].Value != "0.6 MW/(K·t^(2/3))" || info.Attributes[3].Value != "-0.5 x" {
		t.Fatalf("attribute values modified: %+v", info.Attributes)
	}
	if info.Attributes[4].AttributeID != nil {
		t.Fatalf("expected nil attributeId, got %+v", info.Attributes[4])
	}
}

func TestGetShipShowInfoErrorsAndMissingItemID(t *testing.T) {
	// Missing ship_item_id must fail without calling show_info (never fall back to type_id).
	caller := &recordingCaller{}
	if _, err := GetShipShowInfo(context.Background(), caller, "Reaper One", map[string]any{"type_id": 95968}); err == nil {
		t.Fatal("expected error when ship_item_id is missing")
	}
	if caller.gotCommand != "" {
		t.Fatalf("expected no command called when ship_item_id missing, got %q", caller.gotCommand)
	}

	// Structured errors are propagated cleanly so callers can degrade gracefully.
	for _, pe := range []*ProtocolError{
		{Code: "game_error", Reason: "unknown_object"},
		{Code: "game_error", Reason: "no_ship"},
		{Code: "scope_denied", Reason: "missing_scope"},
		{Code: "pipe_error", Reason: "timeout"},
		{Code: "unknown_command", Reason: "unsupported"},
	} {
		if _, err := GetShipShowInfo(context.Background(), stubCaller{err: pe}, "Reaper One", map[string]any{"ship_item_id": "1000002216224"}); err == nil {
			t.Fatalf("expected error for %v", pe)
		}
	}
}
