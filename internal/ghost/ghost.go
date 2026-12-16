// Package ghost resolves and communicates with the EVE Frontier GhostProtocol CLI
// using minimal read-only ("observe") scopes.
package ghost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CommandRunner abstracts subprocess execution so tests never contact ghostprotocol.exe.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin []byte) (stdout, stderr []byte, err error)
}

// EnvCommandRunner is an optional extension of CommandRunner that accepts
// extra environment variables (KEY=VALUE) merged onto the child process environment.
type EnvCommandRunner interface {
	RunWithEnv(ctx context.Context, name string, args []string, env []string, stdin []byte) (stdout, stderr []byte, err error)
}

// ExecRunner invokes local binaries via os/exec.
type ExecRunner struct{}

// Run executes the target binary with optional stdin bytes.
func (r ExecRunner) Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	return r.RunWithEnv(ctx, name, args, nil, stdin)
}

// RunWithEnv executes the target binary with optional extra environment variables and stdin bytes.
func (ExecRunner) RunWithEnv(ctx context.Context, name string, args []string, env []string, stdin []byte) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	if len(env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), env)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func mergeEnv(base, overrides []string) []string {
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	idxByKey := make(map[string]int, len(base)+len(overrides))
	add := func(entry string) {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			return
		}
		if idx, exists := idxByKey[k]; exists {
			out[idx] = entry
			return
		}
		idxByKey[k] = len(out)
		out = append(out, entry)
	}
	for _, entry := range base {
		add(entry)
	}
	for _, entry := range overrides {
		add(entry)
	}
	return out
}

// WineRuntime holds the Wine/Proton binary and environment settings needed to
// invoke a Windows GhostProtocol CLI inside a Linux Wine/Lutris/Proton prefix.
type WineRuntime struct {
	WineBin    string   `json:"wineBin,omitempty"`
	WinePrefix string   `json:"winePrefix,omitempty"`
	ExtraEnv   []string `json:"-"`
}

// ResolvedCLI describes the located GhostProtocol CLI binary and server.
type ResolvedCLI struct {
	Path       string `json:"path"`
	Server     string `json:"server"`
	Exists     bool   `json:"exists"`
	Explicit   bool   `json:"explicit"`
	UseWine    bool   `json:"useWine"`
	WinePrefix string `json:"winePrefix,omitempty"`
	WineBin    string `json:"wineBin,omitempty"`
}

// GameClient describes an open EVE Frontier client returned by `ghostprotocol list`.
type GameClient struct {
	CharacterID   string   `json:"characterId"`
	CharacterName string   `json:"characterName"`
	Paired        bool     `json:"paired"`
	Programs      []string `json:"programs,omitempty"`
}

// KnownSystem represents a system returned by `list_known_systems`.
type KnownSystem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Region        string   `json:"region,omitempty"`
	DistanceLY    *float64 `json:"distanceLy,omitempty"`
	StargateJumps *int     `json:"stargateJumps,omitempty"`
	Via           []string `json:"via,omitempty"`
	Visited       bool     `json:"visited,omitempty"`
}

// KnownSystemsResult captures the current system and reachable star-map systems.
type KnownSystemsResult struct {
	Here    KnownSystem   `json:"here"`
	Systems []KnownSystem `json:"systems"`
}

// SystemMapData holds telemetry from `get_system_map`.
type SystemMapData struct {
	SolarSystemID    string   `json:"solarSystemId"`
	SolarSystemName  string   `json:"solarSystemName"`
	CrudeUmbra       *float64 `json:"crudeUmbra,omitempty"`
	InfestationIndex *int     `json:"infestationIndex,omitempty"`
	ResourceLabel    string   `json:"resourceLabel,omitempty"`
}

// SystemMapInfo holds star metadata parsed from `get_map_info`.
type SystemMapInfo struct {
	SpectralClass string `json:"spectralClass,omitempty"`
	PlanetCount   *int   `json:"planetCount,omitempty"`
	MoonCount     *int   `json:"moonCount,omitempty"`
	BeltCount     *int   `json:"beltCount,omitempty"`
}

// ShipSnapshot captures the read-only ship, section, module, and link responses from GhostProtocol.
type ShipSnapshot struct {
	ShipState map[string]any `json:"shipState"`
	Sections  map[string]any `json:"sections"`
	Modules   map[string]any `json:"modules"`
	Links     map[string]any `json:"links,omitempty"`
}

// Client wraps read-only GhostProtocol CLI invocations.
type Client struct {
	mu              sync.RWMutex
	cli             ResolvedCLI
	program         string
	scopes          string
	runner          CommandRunner
	wineProbe       func(targetPrefix string) WineRuntime
	wineBinOverride string
	execSem         chan struct{}
}

// NewClient constructs a GhostProtocol CLI client.
func NewClient(cli ResolvedCLI, program, scopes string, runner CommandRunner) *Client {
	if program == "" {
		program = "reapers-helper"
	}
	if scopes == "" {
		scopes = "observe"
	}
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Client{
		cli:             cli,
		program:         program,
		scopes:          scopes,
		runner:          runner,
		wineProbe:       detectRunningWineRuntime,
		wineBinOverride: strings.TrimSpace(os.Getenv("REAPERS_HELPER_WINE")),
		execSem:         make(chan struct{}, 1),
	}
}

// CLI returns the resolved binary metadata.
func (c *Client) CLI() ResolvedCLI {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cli
}

// SetCLI updates the resolved GhostProtocol CLI binary metadata safely at runtime.
func (c *Client) SetCLI(cli ResolvedCLI) {
	c.mu.Lock()
	c.cli = cli
	c.mu.Unlock()
}

// ResolveCLI locates ghostprotocol/armyofone/swarm across Windows, macOS, and Linux (Wine/Lutris/Proton/WSL).
func ResolveCLI(explicitPath, server string) ResolvedCLI {
	home, _ := os.UserHomeDir()
	exists := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	extraPrefixes := discoverLinuxWinePrefixes(home)
	cli := resolveCLIWithPrefixesAndDrives(runtime.GOOS, explicitPath, server, home, os.Getenv("WINEPREFIX"), extraPrefixes, localFixedDrives(), exists, exec.LookPath)
	return populateWineBin(cli, exists)
}

func populateWineBin(cli ResolvedCLI, exists func(string) bool) ResolvedCLI {
	if !cli.UseWine {
		return cli
	}
	if envWine := strings.TrimSpace(os.Getenv("REAPERS_HELPER_WINE")); envWine != "" {
		cli.WineBin = envWine
	} else if rt := detectRunningWineRuntime(cli.WinePrefix); rt.WineBin != "" {
		cli.WineBin = rt.WineBin
	} else if proton := strings.TrimSpace(os.Getenv("PROTONPATH")); proton != "" {
		cand := path.Join(proton, "files", "bin", "wine")
		if exists(cand) {
			cli.WineBin = cand
		}
	}
	return cli
}

// ResolveCLIWith resolves the CLI using injected platform probes (for deterministic tests).
func ResolveCLIWith(
	goos, explicitPath, server, home, winePrefix string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return resolveCLIWithPrefixesAndDrives(goos, explicitPath, server, home, winePrefix, nil, []string{"C:"}, exists, lookPath)
}

// ResolveCLIWithDrives resolves the CLI using injected platform probes and Windows fixed drive letters.
func ResolveCLIWithDrives(
	goos, explicitPath, server, home, winePrefix string,
	drives []string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return resolveCLIWithPrefixesAndDrives(goos, explicitPath, server, home, winePrefix, nil, drives, exists, lookPath)
}

func resolveCLIWithPrefixesAndDrives(
	goos, explicitPath, server, home, winePrefix string,
	extraPrefixes []string,
	drives []string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	srv := strings.ToLower(strings.TrimSpace(server))
	if srv == "" {
		srv = "stillness"
	}
	if ep := strings.TrimSpace(explicitPath); ep != "" {
		useWine := needsWine(goos, ep)
		wp := ""
		if useWine {
			wp = inferWinePrefix(ep)
			if wp == "" {
				wp = strings.TrimSpace(winePrefix)
			}
		}
		return ResolvedCLI{
			Path:       ep,
			Server:     inferServer(ep, srv),
			Exists:     exists(ep),
			Explicit:   true,
			UseWine:    useWine,
			WinePrefix: wp,
		}
	}

	servers := []string{srv}
	if srv == "stillness" {
		servers = append(servers, "liminality")
	} else if srv == "liminality" {
		servers = append(servers, "stillness")
	}

	type candidate struct {
		path       string
		server     string
		winePrefix string
	}
	var candidates []candidate
	switch goos {
	case "windows":
		normDrives := normalizeDrives(drives)
		for _, rootRel := range []string{`CCP\EVE Frontier`, `Games\CCP\EVE Frontier`} {
			for _, d := range normDrives {
				for _, s := range servers {
					for _, bin := range []string{"ghostprotocol.exe", "armyofone.exe", "swarm.exe"} {
						candidates = append(candidates, candidate{path: d + `\` + rootRel + `\` + s + `\bin64\` + bin, server: s})
					}
				}
			}
		}
	case "darwin":
		for _, s := range servers {
			for _, bin := range []string{"ghostprotocol", "armyofone", "swarm"} {
				candidates = append(candidates, candidate{path: path.Join(home, "Library", "Application Support", "EVE Frontier", s, "bin64", bin), server: s})
			}
		}
		for _, bin := range []string{"ghostprotocol", "armyofone", "swarm"} {
			candidates = append(candidates, candidate{path: "/Applications/EVE Frontier.app/Contents/Resources/bin64/" + bin, server: srv})
		}
	default:
		var prefixes []string
		seenPrefix := make(map[string]bool)
		addPrefix := func(p string) {
			p = strings.TrimSpace(p)
			if p == "" {
				return
			}
			p = path.Clean(p)
			if seenPrefix[p] {
				return
			}
			seenPrefix[p] = true
			prefixes = append(prefixes, p)
		}
		addPrefix(winePrefix)
		for _, p := range extraPrefixes {
			addPrefix(p)
		}
		if home != "" {
			addPrefix(path.Join(home, "Games", "eve-frontier"))
			addPrefix(path.Join(home, ".wine"))
		}
		for _, wp := range prefixes {
			for _, s := range servers {
				for _, bin := range []string{"ghostprotocol.exe", "armyofone.exe", "swarm.exe"} {
					candidates = append(candidates, candidate{
						path:       path.Join(wp, "drive_c", "CCP", "EVE Frontier", s, "bin64", bin),
						server:     s,
						winePrefix: wp,
					})
				}
			}
		}
		for _, s := range servers {
			for _, bin := range []string{"ghostprotocol.exe", "armyofone.exe", "swarm.exe"} {
				candidates = append(candidates, candidate{path: "/mnt/c/CCP/EVE Frontier/" + s + "/bin64/" + bin, server: s})
			}
		}
	}

	for _, cand := range candidates {
		if exists(cand.path) {
			useWine := needsWine(goos, cand.path)
			wp := cand.winePrefix
			if useWine && wp == "" {
				wp = inferWinePrefix(cand.path)
			}
			return ResolvedCLI{
				Path:       cand.path,
				Server:     cand.server,
				Exists:     true,
				UseWine:    useWine,
				WinePrefix: wp,
			}
		}
	}
	if lookPath != nil {
		for _, bin := range []string{"ghostprotocol", "armyofone", "swarm"} {
			if p, err := lookPath(bin); err == nil && strings.TrimSpace(p) != "" {
				useWine := needsWine(goos, p)
				wp := ""
				if useWine {
					wp = inferWinePrefix(p)
				}
				return ResolvedCLI{
					Path:       p,
					Server:     inferServer(p, srv),
					Exists:     true,
					UseWine:    useWine,
					WinePrefix: wp,
				}
			}
		}
	}
	fallback := "ghostprotocol"
	fallbackPrefix := ""
	if len(candidates) > 0 {
		fallback = candidates[0].path
		fallbackPrefix = candidates[0].winePrefix
	}
	useWine := needsWine(goos, fallback)
	return ResolvedCLI{Path: fallback, Server: srv, Exists: false, UseWine: useWine, WinePrefix: fallbackPrefix}
}

func inferWinePrefix(cliPath string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(cliPath), `\`, "/")
	lower := strings.ToLower(normalized)
	idx := strings.Index(lower, "/drive_c/")
	if idx <= 0 {
		return ""
	}
	return path.Clean(normalized[:idx])
}

// ResolveCLIFromClientExe locates a sibling GhostProtocol CLI next to a running
// EVE Frontier client executable (e.g. exefile.exe in bin64/).
func ResolveCLIFromClientExe(clientExePath, server string) (ResolvedCLI, bool) {
	exists := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	cli, ok := ResolveCLIFromClientExeWith(runtime.GOOS, clientExePath, server, exists)
	if !ok {
		return ResolvedCLI{}, false
	}
	return populateWineBin(cli, exists), true
}

// ResolveCLIFromClientExeWith resolves a sibling GhostProtocol CLI next to clientExePath
// using an injected file existence probe.
func ResolveCLIFromClientExeWith(goos, clientExePath, server string, exists func(string) bool) (ResolvedCLI, bool) {
	trimmed := strings.TrimSpace(clientExePath)
	if trimmed == "" || exists == nil {
		return ResolvedCLI{}, false
	}
	srv := strings.ToLower(strings.TrimSpace(server))
	if srv == "" {
		srv = "stillness"
	}

	dir, sep := splitDirAndSep(trimmed)
	if dir == "" {
		return ResolvedCLI{}, false
	}

	bins := []string{"ghostprotocol", "armyofone", "swarm"}
	if goos == "windows" || strings.HasSuffix(strings.ToLower(trimmed), ".exe") {
		bins = []string{"ghostprotocol.exe", "armyofone.exe", "swarm.exe"}
	}

	var candidates []string
	for _, bin := range bins {
		candidates = append(candidates, joinWithSep(dir, bin, sep))
	}
	if goos == "darwin" && strings.HasSuffix(strings.ToLower(dir), "/contents/macos") {
		resBin64 := path.Join(path.Dir(dir), "Resources", "bin64")
		for _, bin := range []string{"ghostprotocol", "armyofone", "swarm"} {
			candidates = append(candidates, path.Join(resBin64, bin))
		}
	}

	for _, cand := range candidates {
		if exists(cand) {
			useWine := needsWine(goos, cand)
			wp := ""
			if useWine {
				wp = inferWinePrefix(cand)
			}
			return ResolvedCLI{
				Path:       cand,
				Server:     inferServer(cand, srv),
				Exists:     true,
				Explicit:   false,
				UseWine:    useWine,
				WinePrefix: wp,
			}, true
		}
	}
	return ResolvedCLI{}, false
}

func normalizeDrives(drives []string) []string {
	if len(drives) == 0 {
		return []string{"C:"}
	}
	seen := make(map[string]bool, len(drives))
	out := make([]string, 0, len(drives))
	for _, d := range drives {
		cleaned := strings.TrimRight(strings.TrimSpace(d), `\/`)
		if len(cleaned) == 1 && ((cleaned[0] >= 'a' && cleaned[0] <= 'z') || (cleaned[0] >= 'A' && cleaned[0] <= 'Z')) {
			cleaned += ":"
		}
		if len(cleaned) != 2 || cleaned[1] != ':' {
			continue
		}
		upper := strings.ToUpper(cleaned)
		if seen[upper] {
			continue
		}
		seen[upper] = true
		out = append(out, upper)
	}
	if len(out) == 0 {
		return []string{"C:"}
	}
	return out
}

func splitDirAndSep(p string) (string, string) {
	if strings.Contains(p, `\`) {
		idx := strings.LastIndexByte(p, '\\')
		if idx <= 0 {
			return "", `\`
		}
		return p[:idx], `\`
	}
	idx := strings.LastIndexByte(p, '/')
	if idx < 0 {
		return "", "/"
	}
	if idx == 0 {
		return "/", "/"
	}
	return p[:idx], "/"
}

func joinWithSep(dir, elem, sep string) string {
	if dir == "/" {
		return "/" + elem
	}
	return strings.TrimRight(dir, sep) + sep + elem
}

func needsWine(goos, path string) bool {
	if goos != "linux" {
		return false
	}
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".exe") && !strings.HasPrefix(lower, "/mnt/")
}

func inferServer(path, fallback string) string {
	lower := strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
	for _, seg := range strings.Split(lower, "/") {
		if seg == "stillness" || seg == "liminality" {
			return seg
		}
	}
	return fallback
}

func (c *Client) execCLI(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	cli := c.CLI()
	if !cli.Exists {
		return nil, fmt.Errorf("GhostProtocol CLI not found at %s", cli.Path)
	}
	if c.execSem != nil {
		select {
		case c.execSem <- struct{}{}:
			defer func() { <-c.execSem }()
		case <-ctx.Done():
			return nil, fmt.Errorf("ghostprotocol %v cancelled: %w", args, ctx.Err())
		}
	}
	bin := cli.Path
	runArgs := args
	var runEnv []string
	if cli.UseWine {
		wineBin := cli.WineBin
		prefix := cli.WinePrefix
		runEnv = append(runEnv, "WINEDEBUG=-all")
		if c.wineProbe != nil {
			rt := c.wineProbe(prefix)
			if rt.WineBin != "" {
				wineBin = rt.WineBin
			}
			if rt.WinePrefix != "" && (prefix == "" || samePrefix(prefix, rt.WinePrefix)) {
				prefix = rt.WinePrefix
			}
			runEnv = append(runEnv, rt.ExtraEnv...)
		}
		if c.wineBinOverride != "" {
			wineBin = c.wineBinOverride
		}
		if wineBin == "" {
			wineBin = "wine"
		}
		if prefix != "" {
			runEnv = append(runEnv, "WINEPREFIX="+prefix)
		}
		bin = wineBin
		runArgs = append([]string{cli.Path}, args...)
	}
	var stdout, stderr []byte
	var err error
	if envRunner, ok := c.runner.(EnvCommandRunner); ok && len(runEnv) > 0 {
		stdout, stderr, err = envRunner.RunWithEnv(ctx, bin, runArgs, runEnv, stdin)
	} else {
		stdout, stderr, err = c.runner.Run(ctx, bin, runArgs, stdin)
	}
	if err != nil {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("ghostprotocol %v failed: %s", args, msg)
	}
	return bytes.TrimSpace(bytes.TrimPrefix(stdout, []byte("\ufeff"))), nil
}

// ListClients runs `ghostprotocol list` and parses running EVE Frontier clients.
func (c *Client) ListClients(ctx context.Context) ([]GameClient, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	raw, err := c.execCLI(ctx, []string{"list"}, nil)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var rows []map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("decode ghostprotocol list: %w", err)
	}

	clients := make([]GameClient, 0, len(rows))
	for _, row := range rows {
		name := stringVal(row["character_name"])
		if name == "" {
			name = stringVal(row["character"])
		}
		id := stringVal(row["character_id"])
		if name == "" && id == "" {
			continue
		}
		progs := extractPrograms(row["paired_programs"], row["programs"])
		paired := false
		for _, p := range progs {
			if strings.EqualFold(p, c.program) {
				paired = true
				break
			}
		}
		b, hasPairedBool := row["paired"].(bool)
		if hasPairedBool && b && len(progs) == 0 {
			paired = true
		}
		// GhostProtocol CLI 1.0+ `list` omits paired program metadata; probe `--groups api catalog` to verify pairing.
		if !paired && !hasPairedBool && row["paired_programs"] == nil && row["programs"] == nil && name != "" {
			if c.probePaired(ctx, name) {
				paired = true
				progs = append(progs, c.program)
			}
		}
		clients = append(clients, GameClient{
			CharacterID:   id,
			CharacterName: name,
			Paired:        paired,
			Programs:      progs,
		})
	}
	return clients, nil
}

func (c *Client) probePaired(ctx context.Context, character string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := c.execCLI(probeCtx, []string{"--character", character, "--program", c.program, "--groups", "api", "catalog"}, nil)
	return err == nil
}

// Pair runs `ghostprotocol --character <CHAR> pair --program <NAME> --scopes observe`.
// Note: waits up to 70 seconds for the user to approve the in-game popup.
func (c *Client) Pair(ctx context.Context, character string) error {
	if strings.TrimSpace(character) == "" {
		return errors.New("character name is required for pairing")
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()

	args := []string{
		"--character", character,
		"pair",
		"--program", c.program,
		"--scopes", c.scopes,
	}
	_, err := c.execCLI(ctx, args, nil)
	return err
}

// Call invokes a read-only GhostProtocol command via `call-json`.
func (c *Client) Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if arguments == nil {
		arguments = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{
		"command":   command,
		"arguments": arguments,
	})
	if err != nil {
		return nil, err
	}
	args := []string{"--character", character, "--program", c.program, "call-json"}
	raw, err := c.execCLI(ctx, args, payload)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode %s response: %w", command, err)
	}
	if okVal, hasOK := out["ok"].(bool); hasOK && !okVal {
		reason := stringVal(out["error"])
		if reason == "" {
			reason = stringVal(out["message"])
		}
		if reason == "" {
			reason = "command refused"
		}
		return nil, fmt.Errorf("ghostprotocol %s: %s", command, reason)
	}
	if res, ok := out["result"].(map[string]any); ok {
		return res, nil
	}
	return out, nil
}

// ListKnownSystems calls `list_known_systems(limit=25)` and best-effort
// `list_known_systems(limit=25, reachable_only=true)` to gather both nearby
// and stargate-reachable surrounding systems.
func (c *Client) ListKnownSystems(ctx context.Context, character string) (*KnownSystemsResult, error) {
	raw, err := c.Call(ctx, character, "list_known_systems", map[string]any{"limit": 25})
	if err != nil {
		return nil, err
	}
	hereMap, _ := raw["here"].(map[string]any)
	here := parseKnownSystem(hereMap)

	var systems []KnownSystem
	seen := make(map[string]int)
	mergeList := func(resp map[string]any) {
		list, ok := resp["systems"].([]any)
		if !ok {
			return
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			sys := parseKnownSystem(m)
			if sys.ID == "" || sys.Name == "" || sys.ID == here.ID {
				continue
			}
			if idx, exists := seen[sys.ID]; exists {
				// Prefer the richer entry if one has stargate route / visited metadata.
				if systems[idx].StargateJumps == nil && sys.StargateJumps != nil {
					systems[idx].StargateJumps = sys.StargateJumps
				}
				if len(systems[idx].Via) == 0 && len(sys.Via) > 0 {
					systems[idx].Via = sys.Via
				}
				if !systems[idx].Visited && sys.Visited {
					systems[idx].Visited = true
				}
				continue
			}
			seen[sys.ID] = len(systems)
			systems = append(systems, sys)
		}
	}
	mergeList(raw)

	// Best-effort second query for stargate-reachable systems that may be beyond the 25 nearest by LY.
	if total, ok := intPtr(raw["total_matching"]); ok && total != nil && *total > len(systems) {
		if reachableRaw, rErr := c.Call(ctx, character, "list_known_systems", map[string]any{
			"limit":          25,
			"reachable_only": true,
		}); rErr == nil {
			mergeList(reachableRaw)
		}
	}

	return &KnownSystemsResult{Here: here, Systems: systems}, nil
}

// GetSystemMap calls `get_system_map(solar_system_id)`.
func (c *Client) GetSystemMap(ctx context.Context, character string, solarSystemID string) (*SystemMapData, error) {
	args := map[string]any{}
	if idNum, err := strconv.ParseInt(solarSystemID, 10, 64); err == nil {
		args["solar_system_id"] = idNum
	}
	raw, err := c.Call(ctx, character, "get_system_map", args)
	if err != nil {
		return nil, err
	}
	out := &SystemMapData{
		SolarSystemID:   stringVal(raw["solar_system_id"]),
		SolarSystemName: stringVal(raw["solar_system_name"]),
		ResourceLabel:   stringVal(raw["resource_label"]),
	}
	if out.SolarSystemID == "" {
		out.SolarSystemID = solarSystemID
	}
	if v, ok := floatPtr(raw["crude_umbra"]); ok {
		out.CrudeUmbra = v
	}
	if v, ok := intPtr(raw["infestation_index"]); ok {
		out.InfestationIndex = v
	}
	return out, nil
}

// GetMapInfo calls `get_map_info(system)` and parses Spectral Class, Planets, Moons, Asteroid Belts.
func (c *Client) GetMapInfo(ctx context.Context, character, solarSystemID string) (*SystemMapInfo, error) {
	raw, err := c.Call(ctx, character, "get_map_info", map[string]any{"system": solarSystemID})
	if err != nil {
		return nil, err
	}
	info := &SystemMapInfo{}
	if body, ok := raw["body"].([]any); ok {
		for _, entry := range body {
			m, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			caption := strings.TrimSpace(stringVal(m["caption"]))
			textVal := strings.TrimSpace(stringVal(m["text"]))
			switch caption {
			case "Spectral Class":
				info.SpectralClass = parseSpectralLetter(textVal)
			case "Planets":
				info.PlanetCount = parseCommaInt(textVal)
			case "Moons":
				info.MoonCount = parseCommaInt(textVal)
			case "Asteroid Belts":
				info.BeltCount = parseCommaInt(textVal)
			}
		}
	}
	return info, nil
}

// GetShipSnapshot reads get_ship_state, list_sections, list_modules, and best-effort list_module_links.
func (c *Client) GetShipSnapshot(ctx context.Context, character string) (*ShipSnapshot, error) {
	state, err := c.Call(ctx, character, "get_ship_state", nil)
	if err != nil {
		return nil, err
	}
	sections, err := c.Call(ctx, character, "list_sections", nil)
	if err != nil {
		return nil, err
	}
	modules, err := c.Call(ctx, character, "list_modules", nil)
	if err != nil {
		return nil, err
	}
	links, err := c.Call(ctx, character, "list_module_links", nil)
	if err != nil {
		links = nil
	}
	return &ShipSnapshot{ShipState: state, Sections: sections, Modules: modules, Links: links}, nil
}

// ListKillReports reads `list_kill_reports` for the given kind ("kills" or "losses").
func (c *Client) ListKillReports(ctx context.Context, character, kind string) (map[string]any, error) {
	return c.Call(ctx, character, "list_kill_reports", map[string]any{"kind": kind})
}

func parseKnownSystem(m map[string]any) KnownSystem {
	if m == nil {
		return KnownSystem{}
	}
	sys := KnownSystem{
		ID:     stringVal(m["id"]),
		Name:   stringVal(m["name"]),
		Region: stringVal(m["region"]),
	}
	if v, ok := floatPtr(m["distance_ly"]); ok {
		sys.DistanceLY = v
	}
	if v, ok := intPtr(m["stargate_jumps"]); ok {
		sys.StargateJumps = v
	}
	if via, ok := m["via"].([]any); ok {
		for _, item := range via {
			if s := stringVal(item); s != "" {
				sys.Via = append(sys.Via, s)
			}
		}
	}
	if visited, ok := m["visited"].(bool); ok {
		sys.Visited = visited
	}
	return sys
}

func extractPrograms(fields ...any) []string {
	var out []string
	for _, f := range fields {
		list, ok := f.([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			switch v := item.(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					out = append(out, strings.TrimSpace(v))
				}
			case map[string]any:
				if n := stringVal(v["program"]); n != "" {
					out = append(out, n)
				} else if n := stringVal(v["name"]); n != "" {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

func stringVal(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return ""
	}
}

func floatPtr(v any) (*float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		if err == nil {
			return &f, true
		}
	case float64:
		return &x, true
	case int:
		f := float64(x)
		return &f, true
	}
	return nil, false
}

func intPtr(v any) (*int, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			n := int(i)
			return &n, true
		}
	case float64:
		n := int(x)
		return &n, true
	case int:
		return &x, true
	}
	return nil, false
}

func parseCommaInt(raw string) *int {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if cleaned == "" {
		return nil
	}
	n, err := strconv.Atoi(cleaned)
	if err != nil {
		return nil
	}
	return &n
}

func parseSpectralLetter(raw string) string {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return ""
	}
	switch trimmed[0] {
	case 'O', 'B', 'A', 'F', 'G', 'K', 'M':
		return trimmed[:1]
	default:
		return ""
	}
}
