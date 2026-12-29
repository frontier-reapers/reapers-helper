package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/telemetry"
)

type telemetryTestToken struct{}

func (telemetryTestToken) AccessToken(context.Context) (string, error) { return "test", nil }

func TestRevalidateTelemetryAccount(t *testing.T) {
	at := int64(1)
	accounts := []struct {
		name      string
		id        string
		eligible  bool
		consentAt *int64
		version   string
		want      bool
	}{
		{"authorized and consented", "character", true, &at, telemetry.ConsentVersion, true},
		{"different character", "different", true, &at, telemetry.ConsentVersion, false},
		{"ineligible", "character", false, &at, telemetry.ConsentVersion, false},
		{"consent removed", "character", true, nil, telemetry.ConsentVersion, false},
		{"stale consent", "character", true, &at, "telemetry-v0", false},
		{"denied by server", "", false, nil, "", false},
	}
	for _, tc := range accounts {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/api/account/character" || r.ContentLength != 0 {
					t.Errorf("expected account GET without a body, got %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if tc.id == "" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(arsenal.AccountCharacter{
					CharacterID: tc.id, TelemetryEligible: tc.eligible,
					TelemetryConsentAt: tc.consentAt, TelemetryConsentVersion: tc.version,
				})
			}))
			defer srv.Close()
			app := &App{connected: true, account: &arsenal.AccountCharacter{CharacterID: "character"},
				api: arsenal.NewClient(srv.URL, telemetryTestToken{}, srv.Client())}
			if got := app.revalidateTelemetryAccount(context.Background()); got != tc.want {
				t.Errorf("revalidateTelemetryAccount = %v, want %v", got, tc.want)
			}
		})
	}
}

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
