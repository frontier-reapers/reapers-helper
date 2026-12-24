package oauth

import (
	"os"
	"strings"
	"testing"
)

func TestReadmeDocumentsDefaultScopes(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "`"+DefaultScopes+"`") {
		t.Fatalf("README.md must list the exact DefaultScopes: %s", DefaultScopes)
	}
	for _, s := range TelemetryScopes {
		if strings.Contains(DefaultScopes, s) {
			t.Fatalf("DefaultScopes must not include opt-in telemetry scope %s", s)
		}
		if !strings.Contains(string(readme), "`"+s+"`") {
			t.Fatalf("README.md must document optional scope %s", s)
		}
	}
}
