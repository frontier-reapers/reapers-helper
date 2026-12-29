package oauth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/keychain"
)

func TestArsenalTokenRejectionRefreshesBeforeLocalExpiry(t *testing.T) {
	var refreshes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/oauth/token":
			refreshes.Add(1)
			if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-before" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "after", "refresh_token": "refresh-after", "expires_in": 3600,
			})
		case "/api/worlds":
			if r.Header.Get("Authorization") != "Bearer after" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_token","error_description":"Invalid or expired access token"}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	opts := Options{Origin: srv.URL, Store: keychain.NewMemoryStore(), HTTPClient: srv.Client(), Now: func() time.Time { return now }}
	mgr := NewManager(opts)
	if err := mgr.saveLocked(&StoredSession{
		Origin: srv.URL, ClientID: "test-client", AccessToken: "before", RefreshToken: "refresh-before",
		ExpiresAt: now.Add(time.Hour), Scope: "telemetry:write proximity:read",
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	client := arsenal.NewClient(srv.URL, mgr, srv.Client())
	if _, err := client.GetWorlds(ctx); err != nil {
		t.Fatalf("request did not recover: %v", err)
	}
	if token, err := mgr.RefreshRejectedAccessToken(ctx, "before"); token != "" || err != nil {
		t.Fatal("a stale rejection must not return a different session token or refresh again")
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("refresh attempts = %d, want 1", got)
	}
	restored := NewManager(opts)
	session, err := restored.Load()
	if err != nil || session.AccessToken != "after" || session.RefreshToken != "refresh-after" ||
		!restored.HasAllScopes("telemetry:write", "proximity:read") {
		t.Fatal("rotated credentials and unchanged scopes were not persisted")
	}
}
