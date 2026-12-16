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

// ClientDetector optionally reports both whether the game client is running and
// the host executable path of the detected process when available.
type ClientDetector interface {
	Checker
	DetectClient() (running bool, exePath string)
}

// OSChecker inspects host OS processes using minimal resources.
type OSChecker struct{}

// NewOSChecker returns a host-native process checker.
func NewOSChecker() OSChecker { return OSChecker{} }

// IsClientRunning reports whether exefile.exe (or EVE Frontier on macOS) is active.
func (OSChecker) IsClientRunning() bool {
	running, _ := detectClientOS()
	return running
}

// DetectClient reports whether exefile.exe (or EVE Frontier on macOS) is active
// and returns the host executable path if it can be inspected.
func (OSChecker) DetectClient() (bool, string) {
	return detectClientOS()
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
	return extractClientExePath(comm, cmdline, "") != ""
}

// extractClientExePath extracts an absolute host executable path for the game client
// from process metadata when available.
func extractClientExePath(comm, cmdline, exeLink string) string {
	for _, cand := range []string{exeLink, comm} {
		cleaned := strings.Trim(strings.TrimSpace(cand), `"'`)
		if isAbsoluteHostPath(cleaned) && isTargetExe(cleaned) {
			return cleaned
		}
	}
	return extractPathFromCmdline(cmdline)
}

func extractPathFromCmdline(cmdline string) string {
	trimmed := strings.TrimSpace(cmdline)
	if trimmed == "" {
		return ""
	}
	if unquoted := strings.Trim(trimmed, `"'`); isAbsoluteHostPath(unquoted) && isTargetExe(unquoted) {
		return unquoted
	}
	for _, field := range strings.Fields(trimmed) {
		cand := strings.Trim(field, `"'`)
		if isAbsoluteHostPath(cand) && isTargetExe(cand) {
			return cand
		}
	}
	lower := strings.ToLower(trimmed)
	for _, suffix := range []string{"exefile.exe", "eve frontier"} {
		searchFrom := 0
		for searchFrom < len(lower) {
			idx := strings.Index(lower[searchFrom:], suffix)
			if idx < 0 {
				break
			}
			end := searchFrom + idx + len(suffix)
			if end < len(trimmed) && !isCmdlineBoundary(trimmed[end]) {
				searchFrom = end
				continue
			}
			// Ensure the suffix is preceded by a path separator or start of token.
			startOfMatch := searchFrom + idx
			if startOfMatch > 0 && trimmed[startOfMatch-1] != '/' && trimmed[startOfMatch-1] != '\\' {
				searchFrom = end
				continue
			}
			if root := findPathStartBefore(trimmed, startOfMatch); root >= 0 {
				cand := strings.Trim(trimmed[root:end], `"'`)
				if isAbsoluteHostPath(cand) && isTargetExe(cand) {
					return cand
				}
			}
			searchFrom = end
		}
	}
	return ""
}

func findPathStartBefore(s string, pos int) int {
	// Walk backwards to find a plausible absolute path root ('/' or 'X:\' / 'X:/')
	// after whitespace or quote, or at index 0. Prefer the furthest valid root in the same argument.
	best := -1
	for i := pos; i >= 0; i-- {
		if s[i] == '"' || s[i] == '\'' {
			if best >= 0 {
				return best
			}
			return -1
		}
		if i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			if isPathRootAt(s, i) {
				best = i
			}
		} else if i == 0 && isPathRootAt(s, 0) {
			best = 0
		}
	}
	return best
}

func isPathRootAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	if s[i] == '/' {
		return true
	}
	return i+2 < len(s) && isASCIIAlpha(s[i]) && s[i+1] == ':' && (s[i+2] == '\\' || s[i+2] == '/')
}

func isCmdlineBoundary(b byte) bool {
	return b == ' ' || b == '\t' || b == '"' || b == '\''
}

func isAbsoluteHostPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isTargetExe(token string) bool {
	if token == "" {
		return false
	}
	normalized := strings.ReplaceAll(token, `\`, "/")
	base := strings.ToLower(filepath.Base(normalized))
	return base == "exefile.exe" || base == "eve frontier"
}
