package main

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestThreatModelListsEveryExportedAppMethod(t *testing.T) {
	raw, err := os.ReadFile("docs/THREAT_MODEL.md")
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	start := strings.Index(content, "## Wails native API surface")
	if start < 0 {
		t.Fatal("docs/THREAT_MODEL.md missing '## Wails native API surface' section")
	}
	section := content[start:]
	if next := strings.Index(section[len("## Wails native API surface"):], "\n## "); next >= 0 {
		section = section[:len("## Wails native API surface")+next]
	}

	// Collect backticked identifiers from the Methods column (2nd column) of the table.
	docMethods := map[string]bool{}
	tickRE := regexp.MustCompile("`([A-Z][A-Za-z0-9]*)`")
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cols := strings.Split(trimmed, "|")
		if len(cols) < 4 {
			continue
		}
		group := strings.TrimSpace(cols[1])
		if group == "" || group == "Group" || strings.HasPrefix(group, "---") {
			continue
		}
		for _, m := range tickRE.FindAllStringSubmatch(cols[2], -1) {
			docMethods[m[1]] = true
		}
	}

	appType := reflect.TypeOf(&App{})
	codeMethods := map[string]bool{}
	for i := 0; i < appType.NumMethod(); i++ {
		codeMethods[appType.Method(i).Name] = true
	}

	var missing, extra []string
	for m := range codeMethods {
		if !docMethods[m] {
			missing = append(missing, m)
		}
	}
	for m := range docMethods {
		if !codeMethods[m] {
			extra = append(extra, m)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)

	if len(missing) > 0 || len(extra) > 0 {
		t.Fatalf("docs/THREAT_MODEL.md Wails method inventory out of sync: missing=%v extra=%v", missing, extra)
	}
}
