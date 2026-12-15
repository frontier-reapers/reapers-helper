package updater

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
)

type persistedState struct {
	LastCheckAt        time.Time `json:"lastCheckAt,omitempty"`
	ETag               string    `json:"etag,omitempty"`
	LastCheckedVersion string    `json:"lastCheckedVersion,omitempty"`
	LastKnownVersion   string    `json:"lastKnownVersion,omitempty"`
}

// DefaultStatePath returns the OS-appropriate path for persisting update check timestamps.
func DefaultStatePath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "reapers-helper", "updater-state.json")
	}
	return filepath.Join(os.TempDir(), "reapers-helper-updater-state.json")
}

func loadState(path string) persistedState {
	if path == "" {
		return persistedState{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("WARN updater read state %q: %v", path, err)
		}
		return persistedState{}
	}
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		log.Printf("WARN updater corrupt state %q: %v", path, err)
		return persistedState{}
	}
	return st
}

func saveState(path string, st persistedState) error {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".updater-state-*.tmp")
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

// nextCheckDelay computes how long to wait before the next GitHub Releases check.
// It returns 0 if a check is due immediately, and caps any wait at interval even if
// the system clock moved backwards.
func nextCheckDelay(now, lastCheckAt time.Time, interval time.Duration) time.Duration {
	if interval <= 0 || lastCheckAt.IsZero() {
		return 0
	}
	if lastCheckAt.After(now) {
		return interval
	}
	elapsed := now.Sub(lastCheckAt)
	if elapsed >= interval {
		return 0
	}
	return interval - elapsed
}
