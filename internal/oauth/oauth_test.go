package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/keychain"
)

func TestOAuthLoginRefreshLogout(t *testing.T) {
	var (
		mu              sync.Mutex
		registeredName  string
		expectedCh      string
		refreshCalls    int
		revokedToken    string
		currentRefresh  = "ref-1"
		expectedClient  = "client-abc"
		expectedOrigin  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/oauth/register":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			registeredName, _ = body["client_name"].(string)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": expectedClient})

		case "/api/oauth/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if r.Form.Get("resource") != expectedOrigin+"/api" {
				http.Error(w, `{"error":"invalid_target"}`, http.StatusBadRequest)
				return
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				verifier := r.Form.Get("code_verifier")
				sum := sha256.Sum256([]byte(verifier))
				gotCh := base64.RawURLEncoding.EncodeToString(sum[:])
				mu.Lock()
				wantCh := expectedCh
				mu.Unlock()
				if gotCh != wantCh {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc-1",
					"refresh_token": "ref-1",
					"expires_in":    120,
					"scope":         "account:read map:read map:write",
				})
			case "refresh_token":
				mu.Lock()
				refreshCalls++
				if r.Form.Get("refresh_token") != currentRefresh {
					mu.Unlock()
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				currentRefresh = "ref-2"
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "acc-2",
					"refresh_token": "ref-2",
					"expires_in":    900,
					"scope":         "account:read map:read map:write",
				})
			default:
				http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			}

		case "/api/oauth/revoke":
			_ = r.ParseForm()
			mu.Lock()
			revokedToken = r.Form.Get("token")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	expectedOrigin = srv.URL

	store := keychain.NewMemoryStore()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	mgr := NewManager(Options{
		Origin:     srv.URL,
		Store:      store,
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return now },
		OpenURL: func(ctx context.Context, rawURL string) error {
			u, err := url.Parse(rawURL)
			if err != nil {
				return err
			}
			q := u.Query()
			mu.Lock()
			expectedCh = q.Get("code_challenge")
			mu.Unlock()
			cb, err := url.Parse(q.Get("redirect_uri"))
			if err != nil {
				return err
			}
			cbQ := cb.Query()
			cbQ.Set("code", "code-xyz")
			cbQ.Set("state", q.Get("state"))
			cbQ.Set("iss", srv.URL)
			cb.RawQuery = cbQ.Encode()
			go func() {
				resp, err := http.Get(cb.String())
				if err == nil {
					_ = resp.Body.Close()
				}
			}()
			return nil
		},
	})

	sess, err := mgr.Login(context.Background())
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if sess.AccessToken != "acc-1" || sess.RefreshToken != "ref-1" {
		t.Fatalf("unexpected session: %+v", sess)
	}
	if registeredName != "Reapers Helper" {
		t.Fatalf("registeredName = %q", registeredName)
	}
	if !mgr.HasScope("map:write") || mgr.HasScope("admin:write") {
		t.Fatalf("unexpected scope checks")
	}

	// Token still valid: no refresh yet.
	tok, err := mgr.AccessToken(context.Background())
	if err != nil || tok != "acc-1" {
		t.Fatalf("AccessToken = (%q, %v), want acc-1", tok, err)
	}
	if refreshCalls != 0 {
		t.Fatalf("expected 0 refreshes, got %d", refreshCalls)
	}

	// Advance past refresh leeway; verify concurrent callers serialize into one refresh.
	now = now.Add(90 * time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := mgr.AccessToken(context.Background())
			if err != nil || got != "acc-2" {
				t.Errorf("concurrent AccessToken = (%q, %v), want acc-2", got, err)
			}
		}()
	}
	wg.Wait()
	if refreshCalls != 1 {
		t.Fatalf("expected exactly 1 serialized refresh, got %d", refreshCalls)
	}

	// Logout revokes latest refresh token and clears keychain.
	if err := mgr.Logout(context.Background()); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if revokedToken != "ref-2" {
		t.Fatalf("revokedToken = %q, want ref-2", revokedToken)
	}
	if _, err := mgr.Load(); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected ErrNotAuthenticated after logout, got %v", err)
	}
}
