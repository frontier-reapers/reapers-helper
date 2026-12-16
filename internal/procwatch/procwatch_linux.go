//go:build linux

package procwatch

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// detectClientOS scans /proc directly without spawning external commands.
// It detects both native binaries and Wine/Proton processes running exefile.exe.
func detectClientOS() (bool, string) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, ""
	}
	foundRunning := false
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
		cmdBytes, _ := os.ReadFile(filepath.Join(pidDir, "cmdline"))
		cmdline := string(bytes.ReplaceAll(cmdBytes, []byte{0}, []byte{' '}))

		if !isTargetExe(comm) && (len(cmdBytes) == 0 || !matchesClientProcess(comm, cmdline)) {
			continue
		}
		foundRunning = true
		exeLink, _ := os.Readlink(filepath.Join(pidDir, "exe"))
		if exePath := extractClientExePath(comm, cmdline, exeLink); exePath != "" {
			return true, exePath
		}
	}
	return foundRunning, ""
}
