package applog

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupWritesLogAndRotates(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "reapers-helper.log")

	cleanup, err := Setup(logPath)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	log.Printf("ERROR test entry")
	cleanup()

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "ERROR test entry") {
		t.Fatalf("expected log entry in file, got %q", string(raw))
	}

	// Oversized log should rotate to .1 on next Setup.
	big := make([]byte, maxLogBytes+10)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(logPath, big, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	cleanup2, err := Setup(logPath)
	if err != nil {
		t.Fatalf("Setup after rotate: %v", err)
	}
	log.Printf("ERROR after rotate")
	cleanup2()

	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated backup %s.1: %v", logPath, err)
	}
	rotatedRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile rotated: %v", err)
	}
	if !strings.Contains(string(rotatedRaw), "ERROR after rotate") {
		t.Fatalf("expected post-rotate entry, got %q", string(rotatedRaw))
	}
}
