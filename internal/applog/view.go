package applog

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// DefaultTailBytes bounds how much of the log file the UI reads at once.
	DefaultTailBytes = 128 * 1024
	// DefaultTailLines bounds how many trailing lines the UI displays.
	DefaultTailLines = 500
)

// View is a bounded snapshot of the tail of the log file for display in the UI.
type View struct {
	Path         string `json:"path"`
	Text         string `json:"text"`
	RedactedText string `json:"redactedText"`
	Truncated    bool   `json:"truncated"`
	Missing      bool   `json:"missing"`
}

// Tail reads the last maxLines lines (at most maxBytes bytes) from path.
// A missing file yields an empty View with Missing set rather than an error.
func Tail(path string, maxLines int, maxBytes int64) (View, error) {
	view := View{Path: path}
	if maxLines <= 0 {
		maxLines = DefaultTailLines
	}
	if maxBytes <= 0 {
		maxBytes = DefaultTailBytes
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			view.Missing = true
			return view, nil
		}
		return view, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return view, err
	}
	start := int64(0)
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
		view.Truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return view, err
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return view, err
	}
	if view.Truncated {
		// Drop the (likely partial) first line.
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			raw = raw[i+1:]
		}
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
		view.Truncated = true
	}
	view.Text = strings.Join(lines, "\n")
	return view, nil
}

// RevealFolder opens the directory containing path in the OS file manager.
func RevealFolder(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
