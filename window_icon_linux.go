//go:build linux

package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const managedDesktopHeader = "# Managed by Reapers Helper"

func prepareWindowIcon() {
	dataHome := xdgDataHome()
	if dataHome == "" {
		return
	}
	if err := ensureLinuxDesktopIcon(dataHome, appIcon); err != nil {
		log.Printf("WARN failed to register Linux desktop icon: %v", err)
	}
}

func xdgDataHome() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share")
}

// ensureLinuxDesktopIcon installs the app PNG and a NoDisplay .desktop file matching
// Wayland app_id / StartupWMClass "reapers-helper" so compositors (e.g. KDE Plasma/KWin)
// resolve the Reapers Helper icon instead of falling back to the generic Wayland icon.
// Existing unmanaged .desktop files are left untouched.
func ensureLinuxDesktopIcon(dataHome string, iconPNG []byte) error {
	iconPath := filepath.Join(dataHome, "icons", "hicolor", "1024x1024", "apps", "reapers-helper.png")
	if err := writeFileIfChanged(iconPath, iconPNG, 0o644); err != nil {
		return err
	}

	desktopPath := filepath.Join(dataHome, "applications", "reapers-helper.desktop")
	if existing, err := os.ReadFile(desktopPath); err == nil {
		if !strings.HasPrefix(string(existing), managedDesktopHeader) {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	entry := fmt.Sprintf(`%s
[Desktop Entry]
Type=Application
Name=Reapers Helper
Comment=EVE Frontier GhostProtocol companion for Reapers Arsenal
Exec=reapers-helper
Icon=%s
StartupWMClass=reapers-helper
NoDisplay=true
`, managedDesktopHeader, iconPath)

	return writeFileIfChanged(desktopPath, []byte(entry), 0o644)
}

func writeFileIfChanged(path string, data []byte, perm os.FileMode) error {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".reapers-helper-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func applyWindowIcon() func() {
	return nil
}

func focusMainWindow() {}

func windowsTrayIconEntry(int) ([]byte, error) {
	return nil, nil
}
