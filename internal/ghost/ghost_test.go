package ghost

import (
	"context"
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
