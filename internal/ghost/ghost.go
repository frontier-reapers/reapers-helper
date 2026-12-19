// Package ghost adapts github.com/frontier-reapers/go-ghostprotocol
// with Reapers Helper defaults (program "reapers-helper", read-only "observe" scope).
package ghost

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/frontier-reapers/go-ghostprotocol"
)

type (
	CommandRunner      = ghostprotocol.CommandRunner
	EnvCommandRunner   = ghostprotocol.EnvCommandRunner
	ExecRunner         = ghostprotocol.ExecRunner
	WineRuntime        = ghostprotocol.WineRuntime
	ResolvedCLI        = ghostprotocol.ResolvedCLI
	GameClient         = ghostprotocol.GameClient
	KnownSystem        = ghostprotocol.KnownSystem
	KnownSystemsResult = ghostprotocol.KnownSystemsResult
	SystemMapData      = ghostprotocol.SystemMapData
	SystemMapInfo      = ghostprotocol.SystemMapInfo
	ShipSnapshot       = ghostprotocol.ShipSnapshot
	Client             = ghostprotocol.Client
)

// NewClient constructs a GhostProtocol CLI client defaulting to program
// "reapers-helper", scope "observe", and honoring REAPERS_HELPER_WINE.
func NewClient(cli ResolvedCLI, program, scopes string, runner CommandRunner) *Client {
	if program == "" {
		program = "reapers-helper"
	}
	if scopes == "" {
		scopes = "observe"
	}
	c := ghostprotocol.NewClient(cli, program, scopes, runner)
	if envWine := strings.TrimSpace(os.Getenv("REAPERS_HELPER_WINE")); envWine != "" {
		c.SetWineBinOverride(envWine)
	}
	return c
}

// ResolveCLI locates ghostprotocol/armyofone/swarm across Windows, macOS, and Linux (Wine/Lutris/Proton/WSL).
func ResolveCLI(explicitPath, server string) ResolvedCLI {
	return ghostprotocol.ResolveCLI(explicitPath, server)
}

// ResolveCLIWith resolves the CLI using injected platform probes (for deterministic tests).
func ResolveCLIWith(
	goos, explicitPath, server, home, winePrefix string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return ghostprotocol.ResolveCLIWith(goos, explicitPath, server, home, winePrefix, exists, lookPath)
}

// ResolveCLIWithDrives resolves the CLI using injected platform probes and Windows fixed drive letters.
func ResolveCLIWithDrives(
	goos, explicitPath, server, home, winePrefix string,
	drives []string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return ghostprotocol.ResolveCLIWithDrives(goos, explicitPath, server, home, winePrefix, drives, exists, lookPath)
}

// ResolveCLIFromClientExe locates a sibling GhostProtocol CLI next to a running EVE Frontier client executable.
func ResolveCLIFromClientExe(clientExePath, server string) (ResolvedCLI, bool) {
	return ghostprotocol.ResolveCLIFromClientExe(clientExePath, server)
}

// ResolveCLIFromClientExeWith resolves a sibling GhostProtocol CLI next to clientExePath using an injected probe.
func ResolveCLIFromClientExeWith(goos, clientExePath, server string, exists func(string) bool) (ResolvedCLI, bool) {
	return ghostprotocol.ResolveCLIFromClientExeWith(goos, clientExePath, server, exists)
}

// VisibleShip describes another player ship rendered by the EVE Frontier client via `list_ships`.
type VisibleShip struct {
	PilotID   string  `json:"pilotId"`
	PilotName string  `json:"pilotName"`
	Name      string  `json:"name,omitempty"`
	TypeName  string  `json:"typeName,omitempty"`
	DistanceM float64 `json:"distanceM"`
	NPC       bool    `json:"npc"`
	IFF       string  `json:"iff,omitempty"`
}

// Caller abstracts invoking a named GhostProtocol command.
type Caller interface {
	Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error)
}

// ListVisibleShips queries `list_ships` (observe scope) and returns visible player ships.
// Transient non-space errors (`not_in_space`, `system_loading`) return an empty slice without error.
func ListVisibleShips(ctx context.Context, caller Caller, character string) ([]VisibleShip, error) {
	resp, err := caller.Call(ctx, character, "list_ships", nil)
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not_in_space") || strings.Contains(msg, "system_loading") {
			return nil, nil
		}
		return nil, err
	}
	return ParseVisibleShips(resp), nil
}

// ParseVisibleShips extracts non-NPC player ships from a GhostProtocol `list_ships` payload.
func ParseVisibleShips(resp map[string]any) []VisibleShip {
	rawShips, ok := resp["ships"].([]any)
	if !ok {
		return nil
	}
	var out []VisibleShip
	for _, entry := range rawShips {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if npc, ok := m["npc"].(bool); ok && npc {
			continue
		}
		pilotID := anyIDString(m["pilot_id"])
		pilotName := anyString(m["pilot_name"])
		if pilotID == "" && pilotName == "" {
			continue
		}
		out = append(out, VisibleShip{
			PilotID:   pilotID,
			PilotName: pilotName,
			Name:      anyString(m["name"]),
			TypeName:  anyString(m["type_name"]),
			DistanceM: anyFloat(m["distance"]),
			NPC:       false,
			IFF:       anyString(m["iff"]),
		})
	}
	return out
}

func anyString(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

const maxSafeFloatInt = 1 << 53

func anyIDString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) || math.Abs(x) >= maxSafeFloatInt {
			return ""
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func anyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}
