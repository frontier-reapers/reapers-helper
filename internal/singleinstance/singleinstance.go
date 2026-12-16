// Package singleinstance enforces a single running instance of the application
// per user session and forwards focus requests from secondary launches.
package singleinstance

import (
	"errors"
	"strings"
	"sync"
)

// ErrAlreadyRunning indicates another instance already holds the single-instance lock.
var ErrAlreadyRunning = errors.New("another instance is already running")

const (
	focusCommand = "FOCUS\n"
	focusAck     = "OK\n"
)

// Lock holds the OS single-instance lock and focus listener for the primary instance.
type Lock struct {
	mu        sync.Mutex
	onFocus   func()
	closeOnce sync.Once
	closeFn   func() error
}

// SetOnFocus registers or replaces the callback invoked when another instance requests focus.
func (l *Lock) SetOnFocus(fn func()) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.onFocus = fn
	l.mu.Unlock()
}

func (l *Lock) fireFocus() {
	if l == nil {
		return
	}
	l.mu.Lock()
	fn := l.onFocus
	l.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

// Close releases the single-instance lock and stops listening for focus requests.
func (l *Lock) Close() error {
	if l == nil {
		return nil
	}
	var err error
	l.closeOnce.Do(func() {
		if l.closeFn != nil {
			err = l.closeFn()
		}
	})
	return err
}

func sanitizeID(appID string) string {
	trimmed := strings.TrimSpace(appID)
	if trimmed == "" {
		return "reapers-helper"
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "reapers-helper"
	}
	return out
}
