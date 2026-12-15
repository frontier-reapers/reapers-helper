//go:build linux

package procwatch

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// isClientRunningOS scans /proc directly without spawning external commands.
// It detects both native binaries and Wine/Proton processes running exefile.exe.
func isClientRunningOS() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		pidDir := filepath.Join("/proc", entry.Name())
		commBytes, _ := os.ReadFile(filepath.Join(pidDir, "comm"))
		comm := string(bytes.TrimSpace(commBytes))
		if isTargetExe(comm) {
			return true
		}
		cmdBytes, err := os.ReadFile(filepath.Join(pidDir, "cmdline"))
		if err != nil || len(cmdBytes) == 0 {
			continue
		}
		cmdline := string(bytes.ReplaceAll(cmdBytes, []byte{0}, []byte{' '}))
		if matchesClientProcess(comm, cmdline) {
			return true
		}
	}
	return false
}
