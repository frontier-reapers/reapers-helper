package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Project invariant: every non-test Go file importing crypto/* must be listed in docs/cbom.cdx.json,
// so the published cryptographic bill of materials cannot silently drift from the code.
func TestCBOMListsEveryCryptoImportingFile(t *testing.T) {
	raw, err := os.ReadFile("docs/cbom.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	var bom struct {
		SpecVersion string `json:"specVersion"`
		Components  []struct {
			Type     string `json:"type"`
			Evidence struct {
				Occurrences []struct {
					Location string `json:"location"`
				} `json:"occurrences"`
			} `json:"evidence"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &bom); err != nil {
		t.Fatal(err)
	}
	if bom.SpecVersion != "1.6" {
		t.Fatalf("CBOM must use CycloneDX 1.6, got %q", bom.SpecVersion)
	}
	listed := map[string]bool{}
	for _, c := range bom.Components {
		if c.Type != "cryptographic-asset" {
			t.Errorf("unexpected component type %q", c.Type)
		}
		for _, o := range c.Evidence.Occurrences {
			if _, err := os.Stat(o.Location); err != nil {
				t.Errorf("CBOM lists missing file %s", o.Location)
			}
			listed[o.Location] = true
		}
	}

	err = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "third_party", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(src), "\t\"crypto/") && !listed[filepath.ToSlash(path)] {
			t.Errorf("%s imports crypto/* but is not listed in docs/cbom.cdx.json", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
