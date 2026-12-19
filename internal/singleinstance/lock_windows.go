//go:build windows

package singleinstance

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

const asfwAny = ^uintptr(0) // ASFW_ANY (0xFFFFFFFF)

var (
	modUser32                    = windows.NewLazySystemDLL("user32.dll")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")
)

func allowSetForegroundWindow() {
	_, _, _ = procAllowSetForegroundWindow.Call(asfwAny)
}

func currentUserScope() string {
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && tu != nil && tu.User.Sid != nil {
		return sanitizeID(tu.User.Sid.String())
	}
	if user := strings.TrimSpace(os.Getenv("USERNAME")); user != "" {
		return sanitizeID(user)
	}
	return "user"
}

// Acquire claims the per-session Windows single-instance lock. If an instance is
// already running, it notifies it to focus its window and returns ErrAlreadyRunning.
func Acquire(appID string, onFocus func()) (*Lock, error) {
	id := sanitizeID(appID)
	mutexName := `Local\` + id + `-single-instance`
	pipeName := `\\.\pipe\` + id + `-` + currentUserScope() + `-single-instance`

	mutexPtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, fmt.Errorf("encode single-instance mutex name: %w", err)
	}
	hMutex, err := windows.CreateMutex(nil, false, mutexPtr)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if hMutex != 0 {
			_ = windows.CloseHandle(hMutex)
		}
		allowSetForegroundWindow()
		_ = notifyExistingWindows(pipeName)
		return nil, ErrAlreadyRunning
	}
	if err != nil {
		return nil, fmt.Errorf("create single-instance mutex: %w", err)
	}

	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		_ = windows.CloseHandle(hMutex)
		return nil, fmt.Errorf("encode single-instance pipe name: %w", err)
	}

	hPipe, err := windows.CreateNamedPipe(
		pipePtr,
		windows.PIPE_ACCESS_DUPLEX,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		1,
		256,
		256,
		0,
		nil,
	)
	if err != nil {
		_ = windows.CloseHandle(hMutex)
		return nil, fmt.Errorf("create single-instance pipe: %w", err)
	}

	lock := &Lock{onFocus: onFocus}
	var closed atomic.Bool
	done := make(chan struct{})

	go func() {
		defer close(done)
		buf := make([]byte, 64)
		for !closed.Load() {
			err := windows.ConnectNamedPipe(hPipe, nil)
			if closed.Load() {
				break
			}
			if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
				if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
					break
				}
				continue
			}

			var n uint32
			if readErr := windows.ReadFile(hPipe, buf, &n, nil); readErr == nil && n > 0 {
				if strings.HasPrefix(string(buf[:n]), "FOCUS") {
					lock.fireFocus()
					var written uint32
					_ = windows.WriteFile(hPipe, []byte(focusAck), &written, nil)
					_ = windows.FlushFileBuffers(hPipe)
				}
			}
			_ = windows.DisconnectNamedPipe(hPipe)
		}
	}()

	lock.closeFn = func() error {
		closed.Store(true)
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			select {
			case <-done:
				goto cleanup
			default:
			}
			if h, dialErr := windows.CreateFile(pipePtr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0); dialErr == nil {
				_ = windows.CloseHandle(h)
			}
			select {
			case <-done:
				goto cleanup
			case <-time.After(10 * time.Millisecond):
			}
		}
	cleanup:
		errPipe := windows.CloseHandle(hPipe)
		errMutex := windows.CloseHandle(hMutex)
		if errPipe != nil {
			return errPipe
		}
		return errMutex
	}

	return lock, nil
}

func notifyExistingWindows(pipeName string) error {
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		h, err := windows.CreateFile(
			pipePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			defer windows.CloseHandle(h)
			var written uint32
			if writeErr := windows.WriteFile(h, []byte(focusCommand), &written, nil); writeErr != nil {
				return writeErr
			}
			ack := make([]byte, 16)
			var n uint32
			_ = windows.ReadFile(h, ack, &n, nil)
			return nil
		}
		if (!errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PIPE_BUSY)) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
}
