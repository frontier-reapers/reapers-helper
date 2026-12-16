//go:build !windows

package singleinstance

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Acquire claims the per-user Unix single-instance lock. If an instance is
// already running, it notifies it to focus its window and returns ErrAlreadyRunning.
func Acquire(appID string, onFocus func()) (*Lock, error) {
	return acquireInDir(defaultDir(appID), appID, onFocus)
}

func defaultDir(appID string) string {
	id := sanitizeID(appID)
	sub := fmt.Sprintf("%s-%d", id, os.Getuid())
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" {
		if st, err := os.Stat(xdg); err == nil && st.IsDir() {
			return filepath.Join(xdg, sub)
		}
	}
	return filepath.Join(os.TempDir(), sub)
}

func acquireInDir(dir, _ string, onFocus func()) (*Lock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create single-instance dir: %w", err)
	}
	lockPath := filepath.Join(dir, "instance.lock")
	sockPath := filepath.Join(dir, "instance.sock")

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open single-instance lock %q: %w", lockPath, err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			_ = notifyExistingUnix(sockPath)
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("lock single-instance file %q: %w", lockPath, err)
	}

	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("listen single-instance socket %q: %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)

	lock := &Lock{onFocus: onFocus}
	var closed atomic.Bool
	done := make(chan struct{})

	go func() {
		defer close(done)
		buf := make([]byte, 64)
		for !closed.Load() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				if closed.Load() {
					break
				}
				continue
			}
			_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
			n, readErr := conn.Read(buf)
			if readErr == nil && n > 0 && strings.HasPrefix(string(buf[:n]), "FOCUS") {
				lock.fireFocus()
				_, _ = conn.Write([]byte(focusAck))
			}
			_ = conn.Close()
		}
	}()

	lock.closeFn = func() error {
		closed.Store(true)
		errLn := ln.Close()
		<-done
		_ = os.Remove(sockPath)
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		errFile := f.Close()
		if errLn != nil {
			return errLn
		}
		return errFile
	}

	return lock, nil
}

func notifyExistingUnix(sockPath string) error {
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		conn, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
		if err == nil {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
			if _, writeErr := conn.Write([]byte(focusCommand)); writeErr != nil {
				return writeErr
			}
			ack := make([]byte, 16)
			_, _ = conn.Read(ack)
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}
