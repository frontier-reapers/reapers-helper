package ghost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRunner struct {
	fn func(name string, args []string, stdin []byte) ([]byte, []byte, error)
}

func (f fakeRunner) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	return f.fn(name, args, stdin)
}

func TestResolveCLIWithPlatforms(t *testing.T) {
	win := ResolveCLIWith("windows", "", "stillness", `C:\Users\me`, "", func(p string) bool {
		return strings.HasSuffix(strings.ToLower(p), `stillness\bin64\ghostprotocol.exe`)
	}, nil)
	if !win.Exists || win.Server != "stillness" || win.UseWine {
		t.Fatalf("unexpected windows resolution: %+v", win)
	}

	lin := ResolveCLIWith("linux", "", "stillness", "/home/me", "/home/me/.wine", func(p string) bool {
		return strings.Contains(p, ".wine/drive_c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe")
	}, nil)
	if !lin.Exists || !lin.UseWine {
		t.Fatalf("unexpected linux wine resolution: %+v", lin)
	}
}

func TestListClientsPairAndTelemetry(t *testing.T) {
	var pairArgs []string
	runner := fakeRunner{fn: func(name string, args []string, stdin []byte) ([]byte, []byte, error) {
		if len(args) == 1 && args[0] == "list" {
			return []byte(`[{"character_id":"1001","character_name":"Reaper One","paired_programs":["reapers-helper"]}]`), nil, nil
		}
		for _, a := range args {
			if a == "pair" {
				pairArgs = append([]string{}, args...)
				return []byte(`{"ok":true}`), nil, nil
			}
		}
		var req struct {
			Command   string         `json:"command"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(stdin, &req)
		switch req.Command {
		case "list_known_systems":
			return []byte(`{"here":{"id":30000001,"name":"SYS|001","region":"Region A"},"systems":[{"id":30000002,"name":"SYS|002","region":"Region A","stargate_jumps":1}]}`), nil, nil
		case "get_system_map":
			return []byte(`{"solar_system_id":30000001,"solar_system_name":"SYS|001","crude_umbra":2.5,"infestation_index":1}`), nil, nil
		case "get_map_info":
			return []byte(`{"body":[{"caption":"Spectral Class","text":"G2V"},{"caption":"Planets","text":"6"},{"caption":"Asteroid Belts","text":"12"}]}`), nil, nil
		case "get_ship_state":
			return []byte(`{"ship_name":"My Ship","type_name":"Assembly"}`), nil, nil
		case "list_sections":
			return []byte(`{"sections":[{"section_id":1,"type_id":98357,"root":true}]}`), nil, nil
		case "list_modules":
			return []byte(`{"modules":[]}`), nil, nil
		case "list_module_links":
			return []byte(`{"links":[{"output_module_id":1,"input_module_id":2}]}`), nil, nil
		default:
			return []byte(`{}`), nil, nil
		}
	}}

	c := NewClient(ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true}, "reapers-helper", "observe", runner)
	ctx := context.Background()

	clients, err := c.ListClients(ctx)
	if err != nil || len(clients) != 1 || !clients[0].Paired || clients[0].CharacterName != "Reaper One" {
		t.Fatalf("ListClients = (%+v, %v)", clients, err)
	}

	if err := c.Pair(ctx, "Reaper One"); err != nil {
		t.Fatalf("Pair: %v", err)
	}
	joined := strings.Join(pairArgs, " ")
	if !strings.Contains(joined, "--scopes observe") || !strings.Contains(joined, "--program reapers-helper") {
		t.Fatalf("unexpected pair args: %q", joined)
	}

	known, err := c.ListKnownSystems(ctx, "Reaper One")
	if err != nil || known.Here.Name != "SYS|001" || len(known.Systems) != 1 {
		t.Fatalf("ListKnownSystems = (%+v, %v)", known, err)
	}
	smap, err := c.GetSystemMap(ctx, "Reaper One", "30000001")
	if err != nil || smap.CrudeUmbra == nil || *smap.CrudeUmbra != 2.5 || smap.InfestationIndex == nil || *smap.InfestationIndex != 1 {
		t.Fatalf("GetSystemMap = (%+v, %v)", smap, err)
	}
	info, err := c.GetMapInfo(ctx, "Reaper One", "30000001")
	if err != nil || info.SpectralClass != "G" || info.PlanetCount == nil || *info.PlanetCount != 6 {
		t.Fatalf("GetMapInfo = (%+v, %v)", info, err)
	}
	snap, err := c.GetShipSnapshot(ctx, "Reaper One")
	if err != nil || snap.Links == nil {
		t.Fatalf("GetShipSnapshot = (%+v, %v)", snap, err)
	}
}

func TestListClientsProbesPairingWhenListOmitsPrograms(t *testing.T) {
	runner := fakeRunner{fn: func(name string, args []string, stdin []byte) ([]byte, []byte, error) {
		if len(args) == 1 && args[0] == "list" {
			return []byte(`[
				{"character_id":2112120164,"character_name":"Scetrov","pid":28128},
				{"character_id":2112120165,"character_name":"AltChar","pid":28129}
			]`), nil, nil
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "--character Scetrov") && strings.Contains(joined, "catalog") {
			return []byte(`{"commands":[],"events":[]}`), nil, nil
		}
		return nil, []byte(`{"code":-32001,"data":{"code":"not_paired"},"message":"This program is not paired with the character in session"}`), errors.New("exit status 1")
	}}

	c := NewClient(ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true}, "reapers-helper", "observe", runner)
	clients, err := c.ListClients(context.Background())
	if err != nil {
		t.Fatalf("ListClients: %v", err)
	}
	if len(clients) != 2 {
		t.Fatalf("expected 2 clients, got %d", len(clients))
	}
	if !clients[0].Paired || clients[0].CharacterName != "Scetrov" {
		t.Fatalf("expected Scetrov to be paired, got %+v", clients[0])
	}
	if clients[1].Paired || clients[1].CharacterName != "AltChar" {
		t.Fatalf("expected AltChar to be unpaired, got %+v", clients[1])
	}
}

type fakeEnvRunner struct {
	fn func(name string, args []string, env []string, stdin []byte) ([]byte, []byte, error)
}

func (f fakeEnvRunner) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	return f.fn(name, args, nil, stdin)
}

func (f fakeEnvRunner) RunWithEnv(_ context.Context, name string, args []string, env []string, stdin []byte) ([]byte, []byte, error) {
	return f.fn(name, args, env, stdin)
}

func TestResolveCLIWithLinuxLutrisDefaultsAndExplicitPrefix(t *testing.T) {
	lutris := ResolveCLIWith("linux", "", "stillness", "/home/me", "", func(p string) bool {
		return p == "/home/me/Games/eve-frontier/drive_c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe"
	}, nil)
	if !lutris.Exists || !lutris.UseWine || lutris.WinePrefix != "/home/me/Games/eve-frontier" {
		t.Fatalf("unexpected linux lutris resolution: %+v", lutris)
	}

	explicit := ResolveCLIWith("linux", "/custom/prefix/drive_c/CCP/EVE Frontier/liminality/bin64/ghostprotocol.exe", "stillness", "/home/me", "", func(p string) bool {
		return true
	}, nil)
	if !explicit.Exists || !explicit.UseWine || explicit.Server != "liminality" || explicit.WinePrefix != "/custom/prefix" {
		t.Fatalf("unexpected explicit linux wine resolution: %+v", explicit)
	}

	wsl := ResolveCLIWith("linux", "", "stillness", "/home/me", "", func(p string) bool {
		return p == "/mnt/c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe"
	}, nil)
	if !wsl.Exists || wsl.UseWine || wsl.WinePrefix != "" {
		t.Fatalf("unexpected wsl resolution: %+v", wsl)
	}
}

func TestExecCLIUsesProbedProtonWineAndEnv(t *testing.T) {
	var gotBin string
	var gotArgs []string
	var gotEnv []string
	runner := fakeEnvRunner{fn: func(name string, args []string, env []string, stdin []byte) ([]byte, []byte, error) {
		gotBin = name
		gotArgs = append([]string(nil), args...)
		gotEnv = append([]string(nil), env...)
		return []byte(`[]`), nil, nil
	}}

	cli := ResolvedCLI{
		Path:       "/home/me/Games/eve-frontier/drive_c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe",
		Server:     "stillness",
		Exists:     true,
		UseWine:    true,
		WinePrefix: "/home/me/Games/eve-frontier",
	}
	c := NewClient(cli, "reapers-helper", "observe", runner)
	c.wineBinOverride = ""
	c.wineProbe = func(targetPrefix string) WineRuntime {
		return WineRuntime{
			WineBin:    "/home/me/.local/share/Steam/compatibilitytools.d/GE-Proton11-19-x86_64/files/bin/wine",
			WinePrefix: "/home/me/Games/eve-frontier",
			ExtraEnv:   []string{"WINEESYNC=1", "WINEFSYNC=1", "WINENTSYNC=1"},
		}
	}

	if _, err := c.ListClients(context.Background()); err != nil {
		t.Fatalf("ListClients: %v", err)
	}
	if gotBin != "/home/me/.local/share/Steam/compatibilitytools.d/GE-Proton11-19-x86_64/files/bin/wine" {
		t.Fatalf("wine bin = %q, want GE-Proton wine", gotBin)
	}
	if len(gotArgs) != 2 || gotArgs[0] != cli.Path || gotArgs[1] != "list" {
		t.Fatalf("args = %v", gotArgs)
	}
	envJoined := strings.Join(gotEnv, " ")
	for _, want := range []string{"WINEDEBUG=-all", "WINEPREFIX=/home/me/Games/eve-frontier", "WINEFSYNC=1", "WINENTSYNC=1"} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("missing %q in env %v", want, gotEnv)
		}
	}

	// Explicit REAPERS_HELPER_WINE override takes precedence over probed runtime.
	c.wineBinOverride = "/opt/custom-wine/bin/wine"
	if _, err := c.ListClients(context.Background()); err != nil {
		t.Fatalf("ListClients with override: %v", err)
	}
	if gotBin != "/opt/custom-wine/bin/wine" {
		t.Fatalf("override wine bin = %q, want /opt/custom-wine/bin/wine", gotBin)
	}
}

func TestMergeEnvOverridesExistingKeys(t *testing.T) {
	merged := mergeEnv(
		[]string{"PATH=/usr/bin", "WINEPREFIX=/old", "WINEDEBUG=err+all"},
		[]string{"WINEPREFIX=/new", "WINEDEBUG=-all", "WINEFSYNC=1"},
	)
	got := strings.Join(merged, "|")
	want := "PATH=/usr/bin|WINEPREFIX=/new|WINEDEBUG=-all|WINEFSYNC=1"
	if got != want {
		t.Fatalf("mergeEnv = %q, want %q", got, want)
	}
}

func TestResolveCLIWithDrives(t *testing.T) {
	// Finds D:\CCP\EVE Frontier\... when C: is absent.
	dDrive := ResolveCLIWithDrives("windows", "", "stillness", `C:\Users\me`, "", []string{"C:", "D:", "E:"}, func(p string) bool {
		return strings.EqualFold(p, `D:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`)
	}, nil)
	if !dDrive.Exists || dDrive.Path != `D:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe` || dDrive.Server != "stillness" {
		t.Fatalf("expected D:\\CCP path, got %+v", dDrive)
	}

	// Finds E:\Games\CCP\EVE Frontier\... when no \CCP root exists.
	gamesDrive := ResolveCLIWithDrives("windows", "", "stillness", `C:\Users\me`, "", []string{"C:", "D:", "E:"}, func(p string) bool {
		return strings.EqualFold(p, `E:\Games\CCP\EVE Frontier\liminality\bin64\ghostprotocol.exe`)
	}, nil)
	if !gamesDrive.Exists || gamesDrive.Path != `E:\Games\CCP\EVE Frontier\liminality\bin64\ghostprotocol.exe` || gamesDrive.Server != "liminality" {
		t.Fatalf("expected E:\\Games\\CCP path, got %+v", gamesDrive)
	}

	// Prioritizes C:\CCP over D:\CCP and \CCP over \Games\CCP.
	priority := ResolveCLIWithDrives("windows", "", "stillness", `C:\Users\me`, "", []string{"C:", "D:"}, func(p string) bool {
		return strings.EqualFold(p, `C:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`) ||
			strings.EqualFold(p, `D:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`) ||
			strings.EqualFold(p, `C:\Games\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`)
	}, nil)
	if priority.Path != `C:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe` {
		t.Fatalf("expected C:\\CCP priority, got %+v", priority)
	}
}

func TestResolveCLIFromClientExeWith(t *testing.T) {
	win, ok := ResolveCLIFromClientExeWith("windows", `F:\Custom\EVE Frontier\liminality\bin64\exefile.exe`, "stillness", func(p string) bool {
		return strings.EqualFold(p, `F:\Custom\EVE Frontier\liminality\bin64\ghostprotocol.exe`)
	})
	if !ok || !win.Exists || win.Explicit || win.Server != "liminality" || win.Path != `F:\Custom\EVE Frontier\liminality\bin64\ghostprotocol.exe` {
		t.Fatalf("unexpected windows sibling resolution: ok=%v cli=%+v", ok, win)
	}

	macApp, ok := ResolveCLIFromClientExeWith("darwin", "/Applications/EVE Frontier.app/Contents/MacOS/EVE Frontier", "stillness", func(p string) bool {
		return p == "/Applications/EVE Frontier.app/Contents/Resources/bin64/ghostprotocol"
	})
	if !ok || !macApp.Exists || macApp.Path != "/Applications/EVE Frontier.app/Contents/Resources/bin64/ghostprotocol" {
		t.Fatalf("unexpected macOS app bundle sibling resolution: ok=%v cli=%+v", ok, macApp)
	}

	wsl, ok := ResolveCLIFromClientExeWith("linux", "/mnt/d/Games/CCP/EVE Frontier/stillness/bin64/exefile.exe", "stillness", func(p string) bool {
		return p == "/mnt/d/Games/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe"
	})
	if !ok || !wsl.Exists || wsl.UseWine {
		t.Fatalf("unexpected WSL sibling resolution: ok=%v cli=%+v", ok, wsl)
	}

	wine, ok := ResolveCLIFromClientExeWith("linux", "/home/u/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/exefile.exe", "stillness", func(p string) bool {
		return p == "/home/u/.wine/drive_c/CCP/EVE Frontier/stillness/bin64/ghostprotocol.exe"
	})
	if !ok || !wine.Exists || !wine.UseWine || wine.WinePrefix != "/home/u/.wine" {
		t.Fatalf("unexpected Wine sibling resolution: ok=%v cli=%+v", ok, wine)
	}

	if _, ok := ResolveCLIFromClientExeWith("windows", "", "stillness", func(string) bool { return true }); ok {
		t.Fatalf("expected empty clientExePath to return ok=false")
	}
}

func TestClientSetCLIConcurrent(t *testing.T) {
	c := NewClient(ResolvedCLI{Path: `C:\a\ghostprotocol.exe`, Exists: false}, "reapers-helper", "observe", fakeRunner{
		fn: func(name string, _ []string, _ []byte) ([]byte, []byte, error) {
			return []byte("[]"), nil, nil
		},
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				c.SetCLI(ResolvedCLI{Path: `D:\b\ghostprotocol.exe`, Exists: true, Server: "stillness"})
				_ = c.CLI()
			}
		}(i)
	}
	wg.Wait()
	if got := c.CLI(); got.Path != `D:\b\ghostprotocol.exe` || !got.Exists {
		t.Fatalf("unexpected final CLI: %+v", got)
	}
}

type blockingRunner struct {
	active        atomic.Int32
	maxConcurrent atomic.Int32
	entered       chan struct{}
	release       chan struct{}
}

func (b *blockingRunner) Run(ctx context.Context, _ string, _ []string, _ []byte) ([]byte, []byte, error) {
	cur := b.active.Add(1)
	defer b.active.Add(-1)
	for {
		prev := b.maxConcurrent.Load()
		if cur <= prev || b.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		default:
		}
	}
	if b.release != nil {
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	return []byte(`[]`), nil, nil
}

func TestClientSerializesSubprocessesAndRespectsCancel(t *testing.T) {
	br := &blockingRunner{
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
	c := NewClient(ResolvedCLI{Path: "/mock/ghostprotocol", Exists: true}, "reapers-helper", "observe", br)

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.ListClients(context.Background())
			errs <- err
		}()
	}

	// Wait until the first call enters the runner.
	select {
	case <-br.entered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first call to enter runner")
	}

	// While the first call is blocked, a second caller with an expiring context should fail cleanly without entering runner.
	cancelCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Call(cancelCtx, "Reaper One", "get_ship_state", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded while waiting on semaphore, got %v", err)
	}

	close(br.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("unexpected ListClients error: %v", err)
		}
	}
	if got := br.maxConcurrent.Load(); got != 1 {
		t.Fatalf("maxConcurrent = %d, want 1", got)
	}
}
