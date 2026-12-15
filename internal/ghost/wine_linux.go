//go:build linux

package ghost

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// discoverLinuxWinePrefixes returns candidate Wine/Lutris/Proton prefixes on Linux
// from any running EVE Frontier process, Lutris game configs, and common defaults.
func discoverLinuxWinePrefixes(home string) []string {
	var prefixes []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = cleanPrefix(p)
		if p == "" {
			return
		}
		key := canonicalPath(p)
		if seen[key] {
			return
		}
		seen[key] = true
		prefixes = append(prefixes, p)
	}

	// 1. Live running EVE Frontier client prefix (works for Lutris, Steam Proton, custom Wine).
	if rt := detectRunningWineRuntimeFromProc("/proc", ""); rt.WinePrefix != "" {
		add(rt.WinePrefix)
	}

	// 2. Lutris game YAML configs (~/.local/share/lutris/games, ~/.config/lutris/games).
	if home != "" {
		for _, p := range discoverLutrisPrefixes(home) {
			add(p)
		}
		// 3. Common default Lutris and Wine prefixes.
		add(filepath.Join(home, "Games", "eve-frontier"))
		add(filepath.Join(home, ".wine"))
	}

	return prefixes
}

// discoverLutrisPrefixes scans Lutris game YAML files for Wine prefixes,
// prioritizing configs whose filename mentions "frontier" or "eve".
func discoverLutrisPrefixes(home string) []string {
	dirs := []string{
		filepath.Join(home, ".local", "share", "lutris", "games"),
		filepath.Join(home, ".config", "lutris", "games"),
	}
	var priorityFiles, otherFiles []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			lower := strings.ToLower(entry.Name())
			if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			if strings.Contains(lower, "frontier") || strings.Contains(lower, "eve") {
				priorityFiles = append(priorityFiles, full)
			} else {
				otherFiles = append(otherFiles, full)
			}
		}
	}
	sort.Strings(priorityFiles)
	sort.Strings(otherFiles)

	var prefixes []string
	for _, file := range append(priorityFiles, otherFiles...) {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, p := range parseLutrisPrefixes(string(data), home) {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes
}

// parseLutrisPrefixes extracts concrete `prefix:` paths from a Lutris YAML file.
func parseLutrisPrefixes(content, home string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "prefix:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "prefix:"))
		val = stripMatchingQuotes(val)
		if val == "" || strings.HasPrefix(val, "$") {
			continue
		}
		if strings.HasPrefix(val, "~/") && home != "" {
			val = filepath.Join(home, val[2:])
		}
		val = cleanPrefix(val)
		if val != "" && !seen[val] {
			seen[val] = true
			out = append(out, val)
		}
	}
	return out
}

func stripMatchingQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"') {
			return strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	return s
}

func detectRunningWineRuntime(targetPrefix string) WineRuntime {
	return detectRunningWineRuntimeFromProc("/proc", targetPrefix)
}

// detectRunningWineRuntimeFromProc inspects /proc for a running EVE Frontier
// exefile.exe process and its matching wineserver to determine the exact
// Wine/Proton binary, WINEPREFIX, and sync environment variables.
func detectRunningWineRuntimeFromProc(procRoot, targetPrefix string) WineRuntime {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return WineRuntime{}
	}

	type procInfo struct {
		prefix   string
		proton   string
		wineBin  string
		syncVars []string
	}

	var exeProcs []procInfo
	var serverProcs []procInfo

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		pidDir := filepath.Join(procRoot, entry.Name())

		commBytes, _ := os.ReadFile(filepath.Join(pidDir, "comm"))
		comm := strings.ToLower(string(bytes.TrimSpace(commBytes)))

		isServer := comm == "wineserver"
		isGame := false
		if !isServer {
			cmdBytes, err := os.ReadFile(filepath.Join(pidDir, "cmdline"))
			if err == nil && len(cmdBytes) > 0 {
				lowerCmd := strings.ToLower(string(bytes.ReplaceAll(cmdBytes, []byte{0}, []byte{' '})))
				if strings.Contains(lowerCmd, "exefile.exe") {
					isGame = true
				}
			}
		}
		if !isServer && !isGame {
			continue
		}

		envBytes, err := os.ReadFile(filepath.Join(pidDir, "environ"))
		if err != nil {
			continue
		}
		envMap := parseNullEnv(envBytes)
		info := procInfo{
			prefix:   strings.TrimSpace(envMap["WINEPREFIX"]),
			proton:   strings.TrimSpace(envMap["PROTONPATH"]),
			syncVars: extractWineSyncEnv(envMap),
		}

		if isServer {
			if exePath, err := os.Readlink(filepath.Join(pidDir, "exe")); err == nil && exePath != "" {
				// Strip Linux "(deleted)" suffix if present.
				exePath = strings.TrimSuffix(exePath, " (deleted)")
				sibling := filepath.Join(filepath.Dir(exePath), "wine")
				if isRegularFile(sibling) {
					info.wineBin = sibling
				}
			}
			serverProcs = append(serverProcs, info)
		} else {
			if info.proton != "" {
				cand := filepath.Join(info.proton, "files", "bin", "wine")
				if isRegularFile(cand) {
					info.wineBin = cand
				}
			}
			exeProcs = append(exeProcs, info)
		}
	}

	var matchedExe *procInfo
	for i := range exeProcs {
		if targetPrefix == "" || samePrefix(targetPrefix, exeProcs[i].prefix) {
			matchedExe = &exeProcs[i]
			break
		}
	}
	if matchedExe == nil && len(exeProcs) > 0 {
		matchedExe = &exeProcs[0]
	}

	desiredPrefix := targetPrefix
	if matchedExe != nil && matchedExe.prefix != "" {
		desiredPrefix = matchedExe.prefix
	}

	var matchedServer *procInfo
	for i := range serverProcs {
		if desiredPrefix != "" && samePrefix(desiredPrefix, serverProcs[i].prefix) {
			matchedServer = &serverProcs[i]
			break
		}
	}
	if matchedServer == nil && len(serverProcs) == 1 && desiredPrefix == "" {
		matchedServer = &serverProcs[0]
	}

	var rt WineRuntime
	if matchedExe != nil {
		rt.WinePrefix = matchedExe.prefix
		rt.WineBin = matchedExe.wineBin
		rt.ExtraEnv = append(rt.ExtraEnv, matchedExe.syncVars...)
	}
	if matchedServer != nil {
		// Prefer the running wineserver's sibling wine binary so protocol versions always match.
		if matchedServer.wineBin != "" {
			rt.WineBin = matchedServer.wineBin
		}
		if rt.WinePrefix == "" && matchedServer.prefix != "" {
			rt.WinePrefix = matchedServer.prefix
		}
		if len(rt.ExtraEnv) == 0 && len(matchedServer.syncVars) > 0 {
			rt.ExtraEnv = append(rt.ExtraEnv, matchedServer.syncVars...)
		}
	}
	return rt
}

func parseNullEnv(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		k, v, ok := strings.Cut(string(entry), "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func extractWineSyncEnv(env map[string]string) []string {
	var out []string
	for _, k := range []string{"WINEESYNC", "WINEFSYNC", "WINENTSYNC"} {
		if v := strings.TrimSpace(env[k]); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func isRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func cleanPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

func canonicalPath(p string) string {
	cleaned := cleanPrefix(p)
	if cleaned == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func samePrefix(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return canonicalPath(a) == canonicalPath(b)
}
