package config

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// Preferences stores user-configurable and cached local runtime preferences.
type Preferences struct {
	GhostCLI                    string       `json:"ghostCli,omitempty"`
	DetectedGhostCLI            string       `json:"detectedGhostCli,omitempty"`
	Settings                    *Settings    `json:"settings,omitempty"`
	Window                      *WindowState `json:"window,omitempty"`
	TelemetryPaused             bool         `json:"telemetryPaused,omitempty"`
	TelemetryPausedUntil        string       `json:"telemetryPausedUntil,omitempty"`
	TelemetryWarningDismissedAt string       `json:"telemetryWarningDismissedAt,omitempty"`
	TelemetryUpgradeDismissed   bool         `json:"telemetryUpgradeDismissed,omitempty"`
	SyncPaused                  bool         `json:"syncPaused,omitempty"`
}

// DefaultPreferencesPath returns the OS-appropriate path for persisting local preferences.
func DefaultPreferencesPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "reapers-helper", "preferences.json")
	}
	return filepath.Join(os.TempDir(), "reapers-helper-preferences.json")
}

// LoadPreferences reads local preferences from path, returning an empty Preferences value if missing or unreadable.
func LoadPreferences(path string) Preferences {
	if path == "" {
		return Preferences{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("WARN config read preferences %q: %v", path, err)
		}
		return Preferences{}
	}
	var prefs Preferences
	if err := json.Unmarshal(raw, &prefs); err != nil {
		log.Printf("WARN config corrupt preferences %q: %v", path, err)
		return Preferences{}
	}
	prefs.GhostCLI = strings.TrimSpace(prefs.GhostCLI)
	prefs.DetectedGhostCLI = strings.TrimSpace(prefs.DetectedGhostCLI)
	return prefs
}

// SavePreferences writes local preferences atomically to path.
func SavePreferences(path string, prefs Preferences) error {
	if path == "" {
		return nil
	}
	prefs.GhostCLI = strings.TrimSpace(prefs.GhostCLI)
	prefs.DetectedGhostCLI = strings.TrimSpace(prefs.DetectedGhostCLI)

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".preferences-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(0o600); err != nil {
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
