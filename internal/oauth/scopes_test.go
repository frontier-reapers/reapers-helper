package oauth

import (
	"os"
	"strings"
	"testing"
)

func TestReadmeAndThreatModelDocumentDefaultScopes(t *testing.T) {
	readmeRaw, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(readmeRaw)
	if !strings.Contains(readme, "`"+DefaultScopes+"`") {
		t.Fatalf("README.md must list the exact DefaultScopes: %s", DefaultScopes)
	}

	threatRaw, err := os.ReadFile("../../docs/THREAT_MODEL.md")
	if err != nil {
		t.Fatal(err)
	}
	threat := string(threatRaw)
	if !strings.Contains(threat, "`"+DefaultScopes+"`") {
		t.Fatalf("docs/THREAT_MODEL.md must list the exact DefaultScopes: %s", DefaultScopes)
	}

	for _, unused := range []string{"killboard:read", "intel:read", "fittings:read"} {
		if strings.Contains(DefaultScopes, unused) {
			t.Fatalf("DefaultScopes must not include unused read scope %s", unused)
		}
	}
	for _, s := range strings.Fields(DefaultScopes) {
		if !strings.Contains(threat, "`"+s+"`") {
			t.Fatalf("docs/THREAT_MODEL.md must document default scope %s", s)
		}
	}
	for _, s := range TelemetryScopes {
		if strings.Contains(DefaultScopes, s) {
			t.Fatalf("DefaultScopes must not include opt-in telemetry scope %s", s)
		}
		if !strings.Contains(readme, "`"+s+"`") {
			t.Fatalf("README.md must document optional scope %s", s)
		}
		if !strings.Contains(threat, "`"+s+"`") {
			t.Fatalf("docs/THREAT_MODEL.md must document optional scope %s", s)
		}
	}
}
