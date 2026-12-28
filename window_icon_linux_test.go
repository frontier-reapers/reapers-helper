//go:build linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureLinuxDesktopIconCreatesAndPreservesUnmanaged(t *testing.T) {
	dataHome := t.TempDir()
	if err := ensureLinuxDesktopIcon(dataHome, appIcon); err != nil {
		t.Fatal(err)
	}

	iconPath := filepath.Join(dataHome, "icons", "hicolor", "1024x1024", "apps", "reapers-helper.png")
	gotIcon, err := os.ReadFile(iconPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotIcon, appIcon) {
		t.Fatalf("installed icon bytes differ from embedded appIcon")
	}

	desktopPath := filepath.Join(dataHome, "applications", "reapers-helper.desktop")
	gotDesktop, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(gotDesktop)
	for _, want := range []string{
		managedDesktopHeader,
		"Icon=" + iconPath,
		"StartupWMClass=reapers-helper",
		"NoDisplay=true",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("desktop file missing %q:\n%s", want, text)
		}
	}

	// Unmanaged desktop entry must never be overwritten.
	custom := "[Desktop Entry]\nName=Custom Reapers Helper\n"
	if err := os.WriteFile(desktopPath, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureLinuxDesktopIcon(dataHome, appIcon); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != custom {
		t.Fatalf("unmanaged desktop file was modified: got %q, want %q", string(after), custom)
	}
}
