package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPreferencesLoadMissingAndCorrupt(t *testing.T) {
	dir := t.TempDir()

	missing := LoadPreferences(filepath.Join(dir, "missing.json"))
	if !reflect.DeepEqual(missing, Preferences{}) {
		t.Fatalf("missing file returned %+v, want empty", missing)
	}

	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	corrupt := LoadPreferences(corruptPath)
	if !reflect.DeepEqual(corrupt, Preferences{}) {
		t.Fatalf("corrupt file returned %+v, want empty", corrupt)
	}

	if empty := LoadPreferences(""); !reflect.DeepEqual(empty, Preferences{}) {
		t.Fatalf("empty path returned %+v, want empty", empty)
	}
}

func TestPreferencesSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "preferences.json")

	want := Preferences{
		GhostCLI:         `D:\Games\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`,
		DetectedGhostCLI: `C:\CCP\EVE Frontier\stillness\bin64\ghostprotocol.exe`,
	}
	if err := SavePreferences(path, Preferences{
		GhostCLI:         "  " + want.GhostCLI + "  ",
		DetectedGhostCLI: "\t" + want.DetectedGhostCLI + "\n",
	}); err != nil {
		t.Fatalf("SavePreferences initial: %v", err)
	}

	got := LoadPreferences(path)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadPreferences = %+v, want %+v", got, want)
	}

	updated := Preferences{DetectedGhostCLI: `E:\EVE\bin64\ghostprotocol.exe`}
	if err := SavePreferences(path, updated); err != nil {
		t.Fatalf("SavePreferences overwrite: %v", err)
	}
	got2 := LoadPreferences(path)
	if !reflect.DeepEqual(got2, updated) {
		t.Fatalf("LoadPreferences after overwrite = %+v, want %+v", got2, updated)
	}

	if err := SavePreferences("", updated); err != nil {
		t.Fatalf("SavePreferences empty path: %v", err)
	}
}

func TestDefaultPreferencesPath(t *testing.T) {
	p := DefaultPreferencesPath()
	if !strings.HasSuffix(p, "preferences.json") {
		t.Fatalf("DefaultPreferencesPath() = %q, expected suffix preferences.json", p)
	}
}
