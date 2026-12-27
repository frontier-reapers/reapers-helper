package applog

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetupWritesLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "reapers-helper.log")

	cleanup, err := Setup(logPath)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	log.Printf("ERROR test entry")
	cleanup()

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "ERROR test entry") {
		t.Fatalf("expected log entry in file, got %q", string(raw))
	}
}

func TestDailyRotationAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper.log")
	now := time.Date(2026, 12, 27, 23, 59, 0, 0, time.UTC)
	files := map[string]string{
		path:                       "previous day's log",
		path + ".1":                "legacy backup",
		path + ".2026-12-21":       "oldest retained day",
		path + ".2026-12-21.1":     "oldest retained size backup",
		path + ".2026-12-20":       "expired day",
		path + ".2026-12-20.1":     "expired size backup",
		path + ".2026-12-20.notes": "not a log archive",
	}
	for name, contents := range files {
		if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, date := range map[string]time.Time{path: now.AddDate(0, 0, -1), path + ".1": now.AddDate(0, 0, -7)} {
		if err := os.Chtimes(name, date, date); err != nil {
			t.Fatal(err)
		}
	}
	r, err := newRotatingLog(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.close() })
	assertLog(t, path+".2026-12-26", files[path])
	for _, suffix := range []string{".1", ".2026-12-20", ".2026-12-20.1"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("expected %s to expire at startup, got %v", suffix, err)
		}
	}
	assertLog(t, path+".2026-12-21", files[path+".2026-12-21"])
	assertLog(t, path+".2026-12-21.1", files[path+".2026-12-21.1"])
	assertLog(t, path+".2026-12-20.notes", files[path+".2026-12-20.notes"])
	writeLog(t, r, "before midnight\n")
	now = now.Add(time.Minute)
	writeLog(t, r, "after midnight\n")
	assertLog(t, path+".2026-12-27", "before midnight\n")
	assertLog(t, path, "after midnight\n")
	for _, suffix := range []string{".2026-12-21", ".2026-12-21.1"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Fatalf("expected %s to expire at midnight, got %v", suffix, err)
		}
	}
}

func TestSizeRotationBoundsDiskUseWithinDay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper.log")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	r, err := newRotatingLog(path, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.close() })
	writeLog(t, r, strings.Repeat("a", maxLogBytes))
	second := strings.Repeat("b", maxLogBytes)
	writeLog(t, r, second)
	writeLog(t, r, strings.Repeat("c", maxLogBytes+1))
	assertLog(t, path+".2026-12-27.1", second)
	contents, err := os.ReadFile(path)
	if err != nil || len(contents) != maxLogBytes || !strings.HasSuffix(string(contents), "[log entry truncated]\n") {
		t.Fatalf("oversized entry should be capped and marked, size=%d, err=%v", len(contents), err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected only active log and one size backup, found %d: %v", len(entries), err)
	}
}

func writeLog(t *testing.T, r *rotatingLog, s string) {
	t.Helper()
	if n, err := r.Write([]byte(s)); err != nil || n != len(s) {
		t.Fatalf("write log: n=%d err=%v", n, err)
	}
}

func assertLog(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s: unexpected contents (got %d bytes, want %d): %v", path, len(got), len(want), err)
	}
}

func TestTailReturnsBoundedTrailingLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.log")

	if v, err := Tail(path, 10, 1024); err != nil || !v.Missing || v.Text != "" {
		t.Fatalf("missing file: view=%+v err=%v", v, err)
	}

	var b strings.Builder
	for i := 1; i <= 50; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", 3))
		b.WriteString("\n")
	}
	b.WriteString("last entry\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := Tail(path, 5, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(v.Text, "\n")
	if len(lines) != 5 || lines[len(lines)-1] != "last entry" || !v.Truncated {
		t.Fatalf("unexpected tail: %+v", v)
	}

	small, err := Tail(path, 1000, 40)
	if err != nil {
		t.Fatal(err)
	}
	if !small.Truncated || !strings.HasSuffix(small.Text, "last entry") || len(small.Text) > 40 {
		t.Fatalf("byte-bounded tail wrong: %+v", small)
	}
}
