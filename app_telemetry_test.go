package main

import (
	"testing"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

func TestHasCurrentTelemetryConsent(t *testing.T) {
	at := int64(1)
	cases := []struct {
		name string
		acct *arsenal.AccountCharacter
		want bool
	}{
		{"no account", nil, false},
		{"never consented", &arsenal.AccountCharacter{}, false},
		{"outdated version", &arsenal.AccountCharacter{TelemetryConsentAt: &at, TelemetryConsentVersion: "telemetry-v0"}, false},
		{"current", &arsenal.AccountCharacter{TelemetryConsentAt: &at, TelemetryConsentVersion: telemetry.ConsentVersion}, true},
	}
	for _, tc := range cases {
		if got := hasCurrentTelemetryConsent(tc.acct); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
