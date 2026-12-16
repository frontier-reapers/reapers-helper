//go:build darwin

package procwatch

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"
)

// detectClientOS checks macOS process command lines via a bounded ps invocation.
func detectClientOS() (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "comm=,args=").Output()
	if err != nil {
		return false, ""
	}
	foundRunning := false
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		if text == "" {
			continue
		}
		if matchesClientProcess("", text) {
			foundRunning = true
			if exePath := extractClientExePath("", text, ""); exePath != "" {
				return true, exePath
			}
		}
	}
	return foundRunning, ""
}
