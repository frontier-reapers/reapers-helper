// Package applog configures file-backed error logging for Reapers Helper.
package applog

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const (
	// EnvLogFile overrides the default log file path.
	EnvLogFile = "REAPERS_HELPER_LOG_FILE"

	maxLogBytes = 2 * 1024 * 1024
)

// DefaultPath returns the OS-appropriate log file path.
func DefaultPath() string {
	if override := strings.TrimSpace(os.Getenv(EnvLogFile)); override != "" {
		return override
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "reapers-helper", "reapers-helper.log")
	}
	return filepath.Join(os.TempDir(), "reapers-helper.log")
}

// SetupDefault initializes standard log output to both stderr and DefaultPath().
func SetupDefault() (func(), string, error) {
	path := DefaultPath()
	cleanup, err := Setup(path)
	return cleanup, path, err
}

// Setup initializes standard log output to both stderr and path, rotating if larger than 2 MiB.
func Setup(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogBytes {
		backup := path + ".1"
		_ = os.Remove(backup)
		_ = os.Rename(path, backup)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	return func() {
		log.SetOutput(os.Stderr)
		_ = f.Close()
	}, nil
}
