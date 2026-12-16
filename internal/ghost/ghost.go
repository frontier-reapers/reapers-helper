// Package ghost adapts github.com/frontier-reapers/go-ghostprotocol
// with Reapers Helper defaults (program "reapers-helper", read-only "observe" scope).
package ghost

import (
	"os"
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
