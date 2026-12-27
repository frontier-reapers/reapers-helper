package applog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxLogBytes = 2 * 1024 * 1024
	retainDays  = 7 // Today plus the preceding six UTC calendar days.
)

type rotatingLog struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
	file *os.File
	day  time.Time
	size int64
}

func newRotatingLog(path string, now func() time.Time) (*rotatingLog, error) {
	today := utcDay(now())
	r := &rotatingLog{path: path, now: now, day: today}
	if info, err := os.Stat(path); err == nil {
		r.day = utcDay(info.ModTime())
		r.size = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	sameDay := r.day.Equal(today)
	if err := r.prepare(today, 0); err != nil {
		return nil, err
	}
	if sameDay {
		r.prune(today)
	}
	return r, nil
}

func utcDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// Rotate even when the app is idle. Write checks the date too so a log entry
// arriving at the boundary never has to wait for the timer to run first.
func (r *rotatingLog) run(stop <-chan struct{}) {
	for {
		r.mu.Lock()
		now := r.now()
		today := utcDay(now)
		if err := r.prepare(today, 0); err != nil {
			fmt.Fprintln(os.Stderr, "WARN app log rotation:", err)
		}
		r.mu.Unlock()

		timer := time.NewTimer(today.AddDate(0, 0, 1).Sub(r.now()))
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (r *rotatingLog) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	originalLen := len(p)
	if originalLen > maxLogBytes {
		const suffix = " ... [log entry truncated]\n"
		line := make([]byte, maxLogBytes)
		copy(line, p[:maxLogBytes-len(suffix)])
		copy(line[maxLogBytes-len(suffix):], suffix)
		p = line
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.prepare(utcDay(r.now()), len(p)); err != nil {
		fmt.Fprintln(os.Stderr, "WARN app log rotation:", err)
		return 0, err
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	if err != nil {
		fmt.Fprintln(os.Stderr, "WARN app log write:", err)
		return n, err
	}
	return originalLen, nil
}

// prepare requires mu once the writer has been shared. Keep one size backup
// and one final segment per day to bound disk use even under heavy logging.
func (r *rotatingLog) prepare(today time.Time, incoming int) error {
	newDay := !r.day.Equal(today)
	if r.size > 0 && (newDay || (incoming > 0 && r.size+int64(incoming) > maxLogBytes)) {
		backup := r.path + "." + r.day.Format(time.DateOnly)
		if !newDay {
			backup += ".1"
		}
		if r.file != nil {
			err := r.file.Close() // Windows requires closing the file before renaming it.
			r.file = nil
			if err != nil {
				return err
			}
		}
		if err := os.Rename(r.path, backup); err != nil {
			return err
		}
		r.size = 0
	}
	if r.file == nil {
		f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		r.file = f
	}
	r.day = today
	if newDay {
		r.prune(today)
	}
	return nil
}

func (r *rotatingLog) prune(today time.Time) {
	dir, base := filepath.Dir(r.path), filepath.Base(r.path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "WARN app log retention:", err)
		return
	}
	oldest := today.AddDate(0, 0, 1-retainDays)
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), base+".")
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		var date time.Time
		if suffix == "1" { // Legacy, undated size backup.
			info, err := entry.Info()
			if err != nil {
				continue
			}
			date = utcDay(info.ModTime())
		} else {
			date, err = time.Parse(time.DateOnly, strings.TrimSuffix(suffix, ".1"))
			if err != nil {
				continue
			}
		}
		if date.Before(oldest) {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintln(os.Stderr, "WARN app log retention:", err)
			}
		}
	}
}

func (r *rotatingLog) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file != nil {
		return r.file.Close()
	}
	return nil
}
