// Package procwatch detects whether an EVE Frontier game client (exefile.exe)
// is currently running so Reapers Helper stays idle when the game is closed.
package procwatch

import (
	"path/filepath"
	"strings"
)

// Checker reports whether the EVE Frontier game client process is running.
type Checker interface {
	IsClientRunning() bool
}

// OSChecker inspects host OS processes using minimal resources.
type OSChecker struct{}

// NewOSChecker returns a host-native process checker.
func NewOSChecker() OSChecker { return OSChecker{} }

// IsClientRunning reports whether exefile.exe (or EVE Frontier on macOS) is active.
func (OSChecker) IsClientRunning() bool {
	return isClientRunningOS()
}

// matchesClientProcess checks a process executable name or command line.
func matchesClientProcess(comm, cmdline string) bool {
	if isTargetExe(comm) {
		return true
	}
	for _, field := range strings.Fields(cmdline) {
		trimmed := strings.Trim(field, `"'`)
		if isTargetExe(trimmed) {
			return true
		}
	}
	return false
}

func isTargetExe(token string) bool {
	if token == "" {
		return false
	}
	normalized := strings.ReplaceAll(token, `\`, "/")
	base := strings.ToLower(filepath.Base(normalized))
	return base == "exefile.exe" || base == "eve frontier"
}
