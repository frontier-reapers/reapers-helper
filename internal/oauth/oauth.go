// Package oauth implements Reapers Arsenal OAuth 2.1 + PKCE (S256) with RFC 7591
// Dynamic Client Registration, desktop loopback redirects, serialized refresh rotation,
// RFC 7009 revocation, and OS keychain storage.
package oauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/keychain"
)

// DefaultScopes are the delegated Member API scopes requested at initial sign-in.
// Telemetry scopes and unused read scopes are deliberately excluded; see UpgradedScopes.
const DefaultScopes = "account:read map:read map:write killboard:write fittings:write intel:write industry:write"

// TelemetryScopes are the opt-in scopes required for presence/proximity and redacted error telemetry.
// They are requested only when the user enables the feature (scope upgrade).
var TelemetryScopes = []string{"telemetry:write", "proximity:read"}

// UpgradedScopes returns DefaultScopes plus TelemetryScopes for the opt-in scope upgrade.
func UpgradedScopes() string {
	return DefaultScopes + " " + strings.Join(TelemetryScopes, " ")
}

const (
	registeredLoopbackURI = "http://127.0.0.1/callback"
	callbackPath          = "/callback"
	refreshLeeway         = 60 * time.Second
)

// ErrNotAuthenticated is returned when no valid session exists in keychain storage.
var ErrNotAuthenticated = errors.New("not authenticated")

// StoredSession is serialized into the OS keychain under a key scoped by origin.
type StoredSession struct {
	Origin       string    `json:"origin"`
	ClientID     string    `json:"client_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Scope        string    `json:"scope"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// BrowserOpener opens an authorization URL in the user's system browser.
type BrowserOpener func(ctx context.Context, rawURL string) error

// Manager handles login, logout, token caching, and serialized refresh rotation.
type Manager struct {
	origin     string
	resource   string
	clientName string
	scopes     string
	store      keychain.Store
	httpClient *http.Client
	openURL    BrowserOpener
	now        func() time.Time

	mu      sync.Mutex
	session *StoredSession
}

// Options configures a Manager instance.
type Options struct {
	Origin     string
	ClientName string
	Scopes     string
	Store      keychain.Store
	HTTPClient *http.Client
	OpenURL    BrowserOpener
	Now        func() time.Time
}

// NewManager constructs an OAuth Manager for the given Reapers Arsenal origin.
func NewManager(opts Options) *Manager {
	origin := strings.TrimRight(opts.Origin, "/")
	clientName := opts.ClientName
	if clientName == "" {
		clientName = "Reapers Helper"
	}
	scopes := opts.Scopes
	if scopes == "" {
		scopes = DefaultScopes
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	opener := opts.OpenURL
	if opener == nil {
		opener = OpenSystemBrowser
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Manager{
		origin:     origin,
		resource:   origin + "/api",
		clientName: clientName,
		scopes:     scopes,
		store:      opts.Store,
		httpClient: httpClient,
		openURL:    opener,
		now:        nowFn,
	}
}

func (m *Manager) storageKey() string {
	return "oauth-session:" + m.origin
}

// Load restores any previously saved session from the OS keychain.
func (m *Manager) Load() (*StoredSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.session != nil {
		cp := *m.session
		return &cp, nil
	}
	raw, err := m.store.Get(m.storageKey())
	if err != nil {
		if errors.Is(err, keychain.ErrNotFound) {
			return nil, ErrNotAuthenticated
		}
		return nil, fmt.Errorf("read keychain: %w", err)
	}
	var sess StoredSession
	if err := json.Unmarshal([]byte(raw), &sess); err != nil {
		return nil, fmt.Errorf("corrupt keychain session: %w", err)
	}
	if sess.Origin != m.origin || sess.ClientID == "" || (sess.AccessToken == "" && sess.RefreshToken == "") {
		return nil, ErrNotAuthenticated
	}
	m.session = &sess
	cp := sess
	return &cp, nil
}

// HasScope reports whether the active session was granted the given scope.
func (m *Manager) HasScope(scope string) bool {
	sess, err := m.Load()
	if err != nil {
		return false
	}
	for _, s := range strings.Fields(sess.Scope) {
		if s == scope {
			return true
		}
	}
	return false
}

// HasAllScopes reports whether the active session holds every requested scope.
func (m *Manager) HasAllScopes(scopes ...string) bool {
	for _, s := range scopes {
		if !m.HasScope(s) {
			return false
		}
	}
	return true
}

// AccessTokenHasScopes checks the current token and its scopes together. It
// does not refresh or substitute a different token for the caller.
func (m *Manager) AccessTokenHasScopes(token string, scopes ...string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if token == "" || m.session == nil || m.session.AccessToken != token {
		return false
	}
	granted := strings.Fields(m.session.Scope)
	for _, scope := range scopes {
		if !slices.Contains(granted, scope) {
			return false
		}
	}
	return true
}

// GrantedScopes returns the space-split scopes currently held by the session.
func (m *Manager) GrantedScopes() []string {
	sess, err := m.Load()
	if err != nil {
		return nil
	}
	return strings.Fields(sess.Scope)
}

func (m *Manager) saveLocked(sess *StoredSession) error {
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	if err := m.store.Set(m.storageKey(), string(raw)); err != nil {
		return fmt.Errorf("save keychain: %w", err)
	}
	cp := *sess
	m.session = &cp
	return nil
}

func (m *Manager) clearLocked() error {
	m.session = nil
	if err := m.store.Delete(m.storageKey()); err != nil {
		return fmt.Errorf("delete keychain: %w", err)
	}
	return nil
}

// Login runs RFC 7591 DCR (if needed), launches the system browser with PKCE S256,
// awaits the loopback callback, verifies state & iss, exchanges the authorization code,
// and stores the resulting tokens in the OS keychain.
func (m *Manager) Login(ctx context.Context) (*StoredSession, error) {
	return m.LoginWithScopes(ctx, m.scopes)
}

// LoginWithScopes runs the authorization flow requesting an explicit space-separated scope set,
// used for the opt-in telemetry scope upgrade. It replaces the stored session on success.
func (m *Manager) LoginWithScopes(ctx context.Context, scopes string) (*StoredSession, error) {
	clientID, err := m.ensureClientID(ctx)
	if err != nil {
		return nil, err
	}

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return nil, err
	}
	state, err := randomBase64URL(24)
	if err != nil {
		return nil, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback callback: %w", err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", port, callbackPath)

	type callbackResult struct {
		code string
		err  error
	}
	resCh := make(chan callbackResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc(callbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errCode := q.Get("error"); errCode != "" {
			desc := q.Get("error_description")
			if desc == "" {
				desc = errCode
			}
			writeCallbackHTML(w, http.StatusBadRequest, "Authorization Failed", desc)
			select {
			case resCh <- callbackResult{err: fmt.Errorf("authorization denied: %s", desc)}:
			default:
			}
			return
		}
		if q.Get("state") != state {
			writeCallbackHTML(w, http.StatusBadRequest, "Authorization Failed", "Invalid OAuth state parameter.")
			select {
			case resCh <- callbackResult{err: errors.New("oauth state mismatch")}:
			default:
			}
			return
		}
		if iss := strings.TrimRight(q.Get("iss"), "/"); iss != "" && iss != m.origin {
			writeCallbackHTML(w, http.StatusBadRequest, "Authorization Failed", "Unexpected authorization issuer.")
			select {
			case resCh <- callbackResult{err: fmt.Errorf("oauth issuer mismatch: got %q, want %q", iss, m.origin)}:
			default:
			}
			return
		}
		code := q.Get("code")
		if code == "" {
			writeCallbackHTML(w, http.StatusBadRequest, "Authorization Failed", "Missing authorization code.")
			select {
			case resCh <- callbackResult{err: errors.New("missing authorization code")}:
			default:
			}
			return
		}
		writeCallbackHTML(w, http.StatusOK, "Connected to Reapers Arsenal", "You can close this browser tab and return to Reapers Helper.")
		select {
		case resCh <- callbackResult{code: code}:
		default:
		}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	authURL := m.buildAuthorizeURL(clientID, redirectURI, challenge, state, scopes)
	if err := m.openURL(ctx, authURL); err != nil {
		return nil, fmt.Errorf("open browser for login: %w", err)
	}

	var code string
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-resCh:
		if res.err != nil {
			return nil, res.err
		}
		code = res.code
	}

	tok, err := m.exchangeCode(ctx, clientID, redirectURI, code, verifier)
	if err != nil {
		return nil, err
	}

	sess := &StoredSession{
		Origin:       m.origin,
		ClientID:     clientID,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		ExpiresAt:    m.now().Add(time.Duration(tok.ExpiresIn) * time.Second),
	}
	if tok.Scope != nil {
		sess.Scope = *tok.Scope
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.saveLocked(sess); err != nil {
		return nil, err
	}
	cp := *sess
	return &cp, nil
}

// AccessToken returns a valid Bearer access token, transparently performing serialized
// refresh-token rotation when close to expiry.
func (m *Manager) AccessToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.session == nil {
		raw, err := m.store.Get(m.storageKey())
		if err != nil {
			if errors.Is(err, keychain.ErrNotFound) {
				return "", ErrNotAuthenticated
			}
			return "", fmt.Errorf("read keychain: %w", err)
		}
		var sess StoredSession
		if err := json.Unmarshal([]byte(raw), &sess); err != nil {
			return "", fmt.Errorf("corrupt keychain session: %w", err)
		}
		m.session = &sess
	}

	if m.session.AccessToken != "" && m.now().Add(refreshLeeway).Before(m.session.ExpiresAt) {
		return m.session.AccessToken, nil
	}
	if m.session.RefreshToken == "" {
		_ = m.clearLocked()
		return "", ErrNotAuthenticated
	}
	return m.rotateAccessTokenLocked(ctx)
}

// RefreshRejectedAccessToken rotates the rejected token even before local expiry.
// An empty result means the rejected credential is no longer current or cannot
// be refreshed. In particular, never retry using a different login's token.
func (m *Manager) RefreshRejectedAccessToken(ctx context.Context, rejected string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rejected == "" || m.session == nil || m.session.AccessToken != rejected || m.session.RefreshToken == "" {
		return "", nil
	}
	return m.rotateAccessTokenLocked(ctx)
}

func (m *Manager) rotateAccessTokenLocked(ctx context.Context) (string, error) {
	tok, err := m.refreshLocked(ctx, m.session.ClientID, m.session.RefreshToken)
	if err != nil {
		var apiErr *TokenError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusUnauthorized) {
			_ = m.clearLocked()
			return "", ErrNotAuthenticated
		}
		return "", err
	}

	updated := &StoredSession{
		Origin:       m.origin,
		ClientID:     m.session.ClientID,
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		Scope:        m.session.Scope,
		ExpiresAt:    m.now().Add(time.Duration(tok.ExpiresIn) * time.Second),
	}
	if updated.RefreshToken == "" {
		updated.RefreshToken = m.session.RefreshToken
	}
	// OAuth refresh responses may omit scope when it is unchanged.
	if tok.Scope != nil {
		updated.Scope = *tok.Scope
	}
	if err := m.saveLocked(updated); err != nil {
		return "", err
	}
	return updated.AccessToken, nil
}

// LogoutOutcome reports the distinct local, OS keychain, and remote revocation results of Logout.
type LogoutOutcome struct {
	LocalSignedOut  bool   `json:"localSignedOut"`
	KeychainCleared bool   `json:"keychainCleared"`
	KeychainError   string `json:"keychainError,omitempty"`
	RemoteAttempted bool   `json:"remoteAttempted"`
	RemoteRevoked   bool   `json:"remoteRevoked"`
	RemoteError     string `json:"remoteError,omitempty"`
	At              string `json:"at,omitempty"`
}

// Logout revokes the stored refresh token server-side (best-effort) and clears the OS keychain.
func (m *Manager) Logout(ctx context.Context) error {
	_, err := m.LogoutWithOutcome(ctx)
	return err
}

// LogoutWithOutcome revokes the stored refresh token server-side (best-effort),
// clears the in-memory session and OS keychain, and reports each outcome separately.
func (m *Manager) LogoutWithOutcome(ctx context.Context) (LogoutOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.session == nil {
		if raw, err := m.store.Get(m.storageKey()); err == nil {
			var sess StoredSession
			if json.Unmarshal([]byte(raw), &sess) == nil {
				m.session = &sess
			}
		}
	}

	outcome := LogoutOutcome{
		LocalSignedOut: true,
		At:             m.now().UTC().Format(time.RFC3339Nano),
	}

	var revokeErr error
	if m.session != nil && m.session.RefreshToken != "" && m.session.ClientID != "" {
		outcome.RemoteAttempted = true
		revokeErr = m.revokeToken(ctx, m.session.ClientID, m.session.RefreshToken)
		if revokeErr == nil {
			outcome.RemoteRevoked = true
		} else {
			outcome.RemoteError = revokeErr.Error()
		}
	}
	clearErr := m.clearLocked()
	if clearErr == nil {
		outcome.KeychainCleared = true
	} else {
		outcome.KeychainError = clearErr.Error()
	}
	return outcome, errors.Join(clearErr, revokeErr)
}

// TokenError represents an OAuth token endpoint error response.
type TokenError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *TokenError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("oauth error (%d %s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("oauth error (%d %s)", e.StatusCode, e.Code)
}

type tokenResponse struct {
	AccessToken  string  `json:"access_token"`
	RefreshToken string  `json:"refresh_token"`
	TokenType    string  `json:"token_type"`
	ExpiresIn    int     `json:"expires_in"`
	Scope        *string `json:"scope"`
}

func (m *Manager) ensureClientID(ctx context.Context) (string, error) {
	if sess, err := m.Load(); err == nil && sess.ClientID != "" {
		return sess.ClientID, nil
	}
	body, err := json.Marshal(map[string]any{
		"client_name":                m.clientName,
		"redirect_uris":              []string{registeredLoopbackURI},
		"token_endpoint_auth_method": "none",
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.origin+"/api/oauth/register", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("register oauth client: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("oauth client registration failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ClientID == "" {
		return "", errors.New("oauth client registration returned empty client_id")
	}
	return out.ClientID, nil
}

func (m *Manager) buildAuthorizeURL(clientID, redirectURI, challenge, state, scopes string) string {
	v := url.Values{}
	v.Set("client_id", clientID)
	v.Set("redirect_uri", redirectURI)
	v.Set("response_type", "code")
	v.Set("code_challenge", challenge)
	v.Set("code_challenge_method", "S256")
	v.Set("resource", m.resource)
	v.Set("scope", scopes)
	v.Set("state", state)
	return m.origin + "/oauth/authorize?" + v.Encode()
}

func (m *Manager) exchangeCode(ctx context.Context, clientID, redirectURI, code, verifier string) (*tokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	form.Set("resource", m.resource)
	return m.postTokenForm(ctx, form)
}

func (m *Manager) refreshLocked(ctx context.Context, clientID, refreshToken string) (*tokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", clientID)
	form.Set("refresh_token", refreshToken)
	form.Set("resource", m.resource)
	return m.postTokenForm(ctx, form)
}

func (m *Manager) postTokenForm(ctx context.Context, form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.origin+"/api/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth token request: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if resp.StatusCode != http.StatusOK {
		var errBody struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(raw, &errBody)
		code := errBody.Error
		if code == "" {
			code = "token_error"
		}
		return nil, &TokenError{StatusCode: resp.StatusCode, Code: code, Message: errBody.ErrorDescription}
	}
	var out tokenResponse
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return nil, errors.New("oauth token endpoint returned invalid payload")
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 900
	}
	return &out, nil
}

func (m *Manager) revokeToken(ctx context.Context, clientID, token string) error {
	form := url.Values{}
	form.Set("token", token)
	form.Set("client_id", clientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.origin+"/api/oauth/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("revoke oauth token: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("revoke oauth token failed (%d)", resp.StatusCode)
	}
	return nil
}

func generatePKCE() (verifier, challenge string, err error) {
	verifier, err = randomBase64URL(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomBase64URL(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeCallbackHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>%s</title>
<style>body{font-family:system-ui,sans-serif;background:#111518;color:#fafae5;display:grid;place-items:center;min-height:100vh;margin:0}
main{background:#1b2126;border:1px solid #323c45;padding:24px 28px;max-width:440px}h1{margin:0 0 8px;font-size:18px;color:#ff4700}p{margin:0;line-height:1.5}</style>
</head><body><main><h1>%s</h1><p>%s</p></main></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(body))
}

// OpenSystemBrowser launches the given HTTPS/loopback URL in the host OS default browser.
func OpenSystemBrowser(ctx context.Context, rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", rawURL)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", rawURL)
	}
	return cmd.Start()
}
