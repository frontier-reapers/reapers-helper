// Package applog configures file-backed logging for Reapers Helper.
package applog

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// EnvLogFile overrides the default log file path.
	EnvLogFile = "REAPERS_HELPER_LOG_FILE"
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

// Setup logs to stderr and path, rotating daily (UTC) and at 2 MiB.
func Setup(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := newRotatingLog(path, time.Now)
	if err != nil {
		return nil, err
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		f.run(stop)
	}()
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	return sync.OnceFunc(func() {
		log.SetOutput(os.Stderr)
		close(stop)
		<-done
		_ = f.close()
	}), nil
}
