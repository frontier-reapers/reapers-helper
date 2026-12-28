package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/keychain"
)

// authServer is a minimal OAuth server that grants whatever scope the test configures.
type authServer struct {
	*httptest.Server
	mu       sync.Mutex
	granted  string
	revoked  []string
	tokenErr int
}

func newAuthServer(t *testing.T, granted string) *authServer {
	t.Helper()
	as := &authServer{granted: granted}
	as.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		as.mu.Lock()
		defer as.mu.Unlock()
		switch r.URL.Path {
		case "/api/oauth/register":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "c1"})
		case "/api/oauth/token":
			if as.tokenErr != 0 {
				http.Error(w, `{"error":"invalid_grant"}`, as.tokenErr)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "acc", "refresh_token": "ref", "expires_in": 900, "scope": as.granted,
			})
		case "/api/oauth/revoke":
			_ = r.ParseForm()
			as.revoked = append(as.revoked, r.Form.Get("token"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(as.Close)
	return as
}

// callback drives the loopback redirect with the supplied query overrides.
func callback(override map[string]string, seen *url.Values) BrowserOpener {
	return func(_ context.Context, rawURL string) error {
		u, err := url.Parse(rawURL)
		if err != nil {
			return err
		}
		q := u.Query()
		if seen != nil {
			*seen = q
		}
		cb, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			return err
		}
		cq := url.Values{"code": {"code"}, "state": {q.Get("state")}}
		for k, v := range override {
			if v == "" {
				cq.Del(k)
			} else {
				cq.Set(k, v)
			}
		}
		cb.RawQuery = cq.Encode()
		go func() {
			if resp, err := http.Get(cb.String()); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
}

func newTestManager(as *authServer, store keychain.Store, open BrowserOpener) *Manager {
	return NewManager(Options{Origin: as.URL, Store: store, HTTPClient: as.Client(), OpenURL: open})
}

func TestInitialLoginOmitsTelemetryScopesAndUpgradeRequestsThem(t *testing.T) {
	as := newAuthServer(t, DefaultScopes)
	var seen url.Values
	mgr := newTestManager(as, keychain.NewMemoryStore(), callback(nil, &seen))

	if _, err := mgr.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, s := range TelemetryScopes {
		if strings.Contains(seen.Get("scope"), s) || mgr.HasScope(s) {
			t.Fatalf("initial login must not request %s", s)
		}
	}
	if seen.Get("code_challenge_method") != "S256" || seen.Get("code_challenge") == "" || seen.Get("state") == "" {
		t.Fatalf("authorize request missing PKCE/state: %v", seen)
	}

	as.mu.Lock()
	as.granted = UpgradedScopes()
	as.mu.Unlock()
	if _, err := mgr.LoginWithScopes(context.Background(), UpgradedScopes()); err != nil {
		t.Fatal(err)
	}
	for _, s := range TelemetryScopes {
		if !strings.Contains(seen.Get("scope"), s) || !mgr.HasScope(s) {
			t.Fatalf("upgrade must request and hold %s", s)
		}
	}
	if !mgr.HasAllScopes(TelemetryScopes...) {
		t.Fatal("expected all telemetry scopes after upgrade")
	}
}

func TestLoginRejectsBadCallbacks(t *testing.T) {
	cases := map[string]map[string]string{
		"state mismatch":  {"state": "forged"},
		"missing state":   {"state": ""},
		"issuer mismatch": {"iss": "https://evil.example"},
		"missing code":    {"code": ""},
		"provider error":  {"error": "access_denied", "code": ""},
	}
	for name, override := range cases {
		t.Run(name, func(t *testing.T) {
			as := newAuthServer(t, DefaultScopes)
			store := keychain.NewMemoryStore()
			mgr := newTestManager(as, store, callback(override, nil))
			if _, err := mgr.Login(context.Background()); err == nil {
				t.Fatal("expected login failure")
			}
			if _, err := mgr.Load(); !errors.Is(err, ErrNotAuthenticated) {
				t.Fatalf("no session may be stored on failure, got %v", err)
			}
		})
	}
}

func TestLoginCancellationAndExpiry(t *testing.T) {
	as := newAuthServer(t, DefaultScopes)
	mgr := newTestManager(as, keychain.NewMemoryStore(), func(context.Context, string) error { return nil })

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := mgr.Login(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := mgr.Login(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected expiry, got %v", err)
	}
}

type failingStore struct{ keychain.Store }

func (failingStore) Set(string, string) error { return errors.New("keychain unavailable") }

func TestUnavailableKeychainNeverFallsBackToPlaintext(t *testing.T) {
	as := newAuthServer(t, DefaultScopes)
	mgr := newTestManager(as, failingStore{keychain.NewMemoryStore()}, callback(nil, nil))
	if _, err := mgr.Login(context.Background()); err == nil || !strings.Contains(err.Error(), "keychain") {
		t.Fatalf("expected keychain error, got %v", err)
	}
	if mgr.HasScope("account:read") {
		t.Fatal("session must not be held when it cannot be persisted")
	}
}

func TestExpiredRefreshTokenClearsLocalCredentials(t *testing.T) {
	as := newAuthServer(t, DefaultScopes)
	now := time.Now()
	store := keychain.NewMemoryStore()
	mgr := NewManager(Options{Origin: as.URL, Store: store, HTTPClient: as.Client(), OpenURL: callback(nil, nil), Now: func() time.Time { return now }})
	if _, err := mgr.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	as.mu.Lock()
	as.tokenErr = http.StatusBadRequest
	as.mu.Unlock()
	if _, err := mgr.AccessToken(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("expected ErrNotAuthenticated, got %v", err)
	}
	if _, err := store.Get(mgr.storageKey()); !errors.Is(err, keychain.ErrNotFound) {
		t.Fatalf("expected keychain entry removed, got %v", err)
	}
}

func TestLogoutRevokesRemotelyAndClearsLocally(t *testing.T) {
	as := newAuthServer(t, DefaultScopes)
	store := keychain.NewMemoryStore()
	mgr := newTestManager(as, store, callback(nil, nil))
	if _, err := mgr.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(as.revoked) != 1 || as.revoked[0] != "ref" {
		t.Fatalf("expected remote revocation of refresh token, got %v", as.revoked)
	}
	if _, err := store.Get(mgr.storageKey()); !errors.Is(err, keychain.ErrNotFound) {
		t.Fatalf("expected local credentials removed, got %v", err)
	}
}

type failingDeleteStore struct {
	keychain.Store
	delErr error
}

func (s failingDeleteStore) Delete(key string) error {
	if s.delErr != nil {
		return s.delErr
	}
	return s.Store.Delete(key)
}

func TestLogoutWithOutcomeReportsAllCombinations(t *testing.T) {
	for _, tc := range []struct {
		name            string
		revokeStatus    int
		delErr          error
		wantKeychainOK  bool
		wantRemoteOK    bool
		wantErrContains []string
	}{
		{name: "clean logout", revokeStatus: http.StatusOK, wantKeychainOK: true, wantRemoteOK: true},
		{name: "remote revoke fails", revokeStatus: http.StatusInternalServerError, wantKeychainOK: true, wantRemoteOK: false, wantErrContains: []string{"500"}},
		{name: "keychain delete fails", revokeStatus: http.StatusOK, delErr: errors.New("keyring locked"), wantKeychainOK: false, wantRemoteOK: true, wantErrContains: []string{"keyring locked"}},
		{name: "both fail without losing either", revokeStatus: http.StatusBadGateway, delErr: errors.New("keyring denied"), wantKeychainOK: false, wantRemoteOK: false, wantErrContains: []string{"502", "keyring denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/oauth/revoke" {
					w.WriteHeader(tc.revokeStatus)
					return
				}
				http.NotFound(w, r)
			}))
			defer srv.Close()

			mem := keychain.NewMemoryStore()
			sessRaw, _ := json.Marshal(StoredSession{
				Origin: srv.URL, ClientID: "c1", AccessToken: "acc", RefreshToken: "ref",
				Scope: DefaultScopes, ExpiresAt: time.Now().Add(time.Hour),
			})
			_ = mem.Set("oauth-session:"+srv.URL, string(sessRaw))
			mgr := NewManager(Options{Origin: srv.URL, Store: failingDeleteStore{Store: mem, delErr: tc.delErr}, HTTPClient: srv.Client()})

			outcome, err := mgr.LogoutWithOutcome(context.Background())
			if !outcome.LocalSignedOut || !outcome.RemoteAttempted || outcome.At == "" {
				t.Fatalf("unexpected base outcome: %+v", outcome)
			}
			if outcome.KeychainCleared != tc.wantKeychainOK || outcome.RemoteRevoked != tc.wantRemoteOK {
				t.Fatalf("outcome = %+v, want keychain=%v remote=%v", outcome, tc.wantKeychainOK, tc.wantRemoteOK)
			}
			if len(tc.wantErrContains) == 0 && err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			for _, want := range tc.wantErrContains {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("err = %v, want substring %q", err, want)
				}
			}
		})
	}
}
