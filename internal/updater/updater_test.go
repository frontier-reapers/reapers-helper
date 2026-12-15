package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSemverAndIsNewer(t *testing.T) {
	cases := []struct {
		candidate string
		current   string
		want      bool
		wantErr   bool
	}{
		{"v0.2.0", "v0.1.0", true, false},
		{"0.2.0", "0.1.9", true, false},
		{"v1.0.0", "v0.9.9", true, false},
		{"v0.1.1", "v0.1.0", true, false},
		{"v0.1.0", "v0.1.0", false, false},
		{"v0.1.0", "v0.2.0", false, false},
		{"v0.2.0-rc.1", "v0.1.0", false, false}, // never auto-update to prerelease
		{"v0.2.0", "v0.2.0-rc.1", true, false},  // stable beats prerelease
		{"v0.2.0", "dev", false, true},          // dev build rejected
		{"bad", "v0.1.0", false, true},
	}

	for _, tc := range cases {
		got, err := IsNewer(tc.candidate, tc.current)
		if (err != nil) != tc.wantErr {
			t.Errorf("IsNewer(%q, %q) err=%v, wantErr=%v", tc.candidate, tc.current, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.candidate, tc.current, got, tc.want)
		}
	}
}

func TestAssetName(t *testing.T) {
	if got := AssetName("windows", "amd64"); got != "reapers-helper-windows-amd64.exe" {
		t.Fatalf("AssetName(windows, amd64) = %q", got)
	}
	if got := AssetName("darwin", "arm64"); got != "reapers-helper-darwin-arm64" {
		t.Fatalf("AssetName(darwin, arm64) = %q", got)
	}
	if got := AssetName("linux", "amd64"); got != "reapers-helper-linux-amd64" {
		t.Fatalf("AssetName(linux, amd64) = %q", got)
	}
}

func TestParseChecksum(t *testing.T) {
	sumWin := strings.Repeat("a", 64)
	sumLin := strings.Repeat("b", 64)
	multi := []byte(sumLin + "  release-assets/reapers-helper-linux-amd64\n" +
		sumWin + " *dist\\reapers-helper-windows-amd64.exe\n")

	got, err := parseChecksum(multi, "reapers-helper-windows-amd64.exe", false)
	if err != nil || got != sumWin {
		t.Fatalf("parseChecksum windows = (%q, %v), want %q", got, err, sumWin)
	}
	got, err = parseChecksum(multi, "reapers-helper-linux-amd64", false)
	if err != nil || got != sumLin {
		t.Fatalf("parseChecksum linux = (%q, %v), want %q", got, err, sumLin)
	}
	if _, err := parseChecksum(multi, "reapers-helper-darwin-arm64", false); err == nil {
		t.Fatalf("expected error for missing darwin entry")
	}
	if _, err := parseChecksum([]byte(sumWin+"\n"), "reapers-helper-windows-amd64.exe", false); err == nil {
		t.Fatalf("expected error for bare digest when allowBare=false")
	}
	got, err = parseChecksum([]byte(strings.ToUpper(sumWin)+"\n"), "reapers-helper-windows-amd64.exe", true)
	if err != nil || got != sumWin {
		t.Fatalf("parseChecksum bare = (%q, %v), want %q", got, err, sumWin)
	}
}

func TestValidateURLAndRedirects(t *testing.T) {
	valid := []string{
		"https://api.github.com/repos/frontier-reapers/reapers-helper/releases/latest",
		"https://github.com/frontier-reapers/reapers-helper/releases/download/v0.2.0/file",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
		"https://release-assets.githubusercontent.com/asset",
	}
	for _, u := range valid {
		if err := validateURL(u, false); err != nil {
			t.Errorf("validateURL(%q) unexpected error: %v", u, err)
		}
	}

	invalid := []string{
		"http://api.github.com/repos/a/b",
		"https://evil.example.com/binary.exe",
		"https://user:pass@github.com/a/b",
		"http://127.0.0.1:8080/test",
		"ftp://github.com/a/b",
	}
	for _, u := range invalid {
		if err := validateURL(u, false); err == nil {
			t.Errorf("validateURL(%q, false) succeeded, want error", u)
		}
	}

	if err := validateURL("http://127.0.0.1:8080/test", true); err != nil {
		t.Errorf("validateURL loopback with allowLoopbackHTTP=true failed: %v", err)
	}

	// Ensure HTTP client blocks redirects to disallowed external hosts.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/payload", http.StatusFound)
	}))
	defer srv.Close()

	client := newSafeHTTPClient(srv.Client(), true)
	if _, err := client.Get(srv.URL); err == nil {
		t.Fatalf("expected redirect to evil.example.com to be blocked")
	}
}

func TestNextCheckDelay(t *testing.T) {
	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	interval := 4 * time.Hour

	if d := nextCheckDelay(base, time.Time{}, interval); d != 0 {
		t.Fatalf("zero lastCheckAt delay = %v, want 0", d)
	}
	if d := nextCheckDelay(base, base.Add(-4*time.Hour), interval); d != 0 {
		t.Fatalf("exact 4h elapsed delay = %v, want 0", d)
	}
	if d := nextCheckDelay(base, base.Add(-2*time.Hour), interval); d != 2*time.Hour {
		t.Fatalf("2h elapsed delay = %v, want 2h", d)
	}
	if d := nextCheckDelay(base, base.Add(3*time.Hour), interval); d != interval {
		t.Fatalf("future clock skew delay = %v, want %v", d, interval)
	}
}

func TestRateLimit4HoursAndETag304(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if r.URL.Path != "/repos/frontier-reapers/reapers-helper/releases/latest" {
			http.NotFound(w, r)
			return
		}
		if n == 1 {
			w.Header().Set("ETag", `"etag-v010"`)
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v0.1.0"})
			return
		}
		if r.Header.Get("If-None-Match") != `"etag-v010"` {
			t.Errorf("expected If-None-Match header on second check, got %q", r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	statePath := filepath.Join(t.TempDir(), "updater-state.json")

	newTestUpdater := func() *Updater {
		return New(Options{
			Enabled:           true,
			Repo:              "frontier-reapers/reapers-helper",
			CurrentVersion:    "v0.1.0",
			CheckInterval:     4 * time.Hour,
			StartupDelay:      -1,
			RestartDelay:      -1,
			StatePath:         statePath,
			APIBaseURL:        srv.URL,
			AllowLoopbackHTTP: true,
			HTTPClient:        srv.Client(),
			Now:               func() time.Time { return now },
		})
	}

	u1 := newTestUpdater()
	u1.CheckAndUpdate(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
	if st := u1.Status(); st.State != "up_to_date" || st.LatestVersion != "v0.1.0" {
		t.Fatalf("unexpected status after first check: %+v", st)
	}

	// Simulate app restart 2 hours later: check must be skipped by persisted state.
	now = now.Add(2 * time.Hour)
	u2 := newTestUpdater()
	u2.CheckAndUpdate(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("expected 2h restart check to be rate-limited; hits = %d", hits.Load())
	}

	// Advance past 4 hours total: conditional request runs and receives 304 Not Modified.
	now = now.Add(2 * time.Hour)
	u2.CheckAndUpdate(context.Background())
	if hits.Load() != 2 {
		t.Fatalf("expected check after 4h; hits = %d", hits.Load())
	}
	if st := u2.Status(); st.State != "up_to_date" || st.LatestVersion != "v0.1.0" {
		t.Fatalf("unexpected status after 304: %+v", st)
	}
}

func TestSelfUpdateEndToEndAndChecksumMismatch(t *testing.T) {
	assetName := AssetName(runtime.GOOS, runtime.GOARCH)
	newBinary := []byte("new-reapers-helper-binary-v0.2.0")
	sum := sha256.Sum256(newBinary)
	goodHex := hex.EncodeToString(sum[:])

	var serveBadHash atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/frontier-reapers/reapers-helper/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v0.2.0",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName, Size: int64(len(newBinary))},
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: srv.URL + "/download/SHA256SUMS.txt"},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(newBinary)
		case "/download/SHA256SUMS.txt":
			h := goodHex
			if serveBadHash.Load() {
				h = strings.Repeat("0", 64)
			}
			_, _ = w.Write([]byte(h + "  release-assets/" + assetName + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		dir = resolved
	}
	exePath := filepath.Join(dir, assetName)
	oldBinary := []byte("old-reapers-helper-binary-v0.1.0")
	if err := os.WriteFile(exePath, oldBinary, 0o755); err != nil {
		t.Fatalf("WriteFile old exe: %v", err)
	}

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	statePath := filepath.Join(dir, "updater-state.json")

	// 1. Checksum mismatch must fail safely without altering the existing binary or leaving temp files.
	serveBadHash.Store(true)
	var relaunched atomic.Bool
	var restarted atomic.Bool
	uBad := New(Options{
		Enabled:           true,
		Repo:              "frontier-reapers/reapers-helper",
		CurrentVersion:    "v0.1.0",
		CheckInterval:     4 * time.Hour,
		StartupDelay:      -1,
		RestartDelay:      -1,
		StatePath:         statePath,
		APIBaseURL:        srv.URL,
		AllowLoopbackHTTP: true,
		HTTPClient:        srv.Client(),
		ExePath:           exePath,
		Now:               func() time.Time { return now },
		RelaunchFn: func(string, []string, int) error {
			relaunched.Store(true)
			return nil
		},
		OnRestart: func() {
			restarted.Store(true)
		},
	})
	uBad.CheckAndUpdate(context.Background())

	if st := uBad.Status(); st.State != "error" || !strings.Contains(st.Error, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %+v", st)
	}
	if relaunched.Load() || restarted.Load() {
		t.Fatalf("relaunch/restart must not run on checksum mismatch")
	}
	gotBytes, _ := os.ReadFile(exePath)
	if string(gotBytes) != string(oldBinary) {
		t.Fatalf("existing binary modified on checksum mismatch")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".reapers-helper-update-") {
			t.Fatalf("leftover staged temp file %q", e.Name())
		}
	}

	// 2. Advance 4 hours and serve matching checksum: should replace executable and trigger relaunch + restart.
	serveBadHash.Store(false)
	now = now.Add(4 * time.Hour)

	var gotExe string
	var gotArgs []string
	var gotPID int
	uGood := New(Options{
		Enabled:           true,
		Repo:              "frontier-reapers/reapers-helper",
		CurrentVersion:    "v0.1.0",
		CheckInterval:     4 * time.Hour,
		StartupDelay:      -1,
		RestartDelay:      -1,
		StatePath:         statePath,
		APIBaseURL:        srv.URL,
		AllowLoopbackHTTP: true,
		HTTPClient:        srv.Client(),
		ExePath:           exePath,
		Args:              []string{"--flag"},
		Now:               func() time.Time { return now },
		RelaunchFn: func(p string, args []string, waitPID int) error {
			relaunched.Store(true)
			gotExe = p
			gotArgs = args
			gotPID = waitPID
			return nil
		},
		OnRestart: func() {
			restarted.Store(true)
		},
	})
	uGood.CheckAndUpdate(context.Background())

	if !relaunched.Load() || !restarted.Load() {
		t.Fatalf("expected relaunch (%v) and restart (%v)", relaunched.Load(), restarted.Load())
	}
	if gotExe != exePath || len(gotArgs) != 1 || gotArgs[0] != "--flag" || gotPID != os.Getpid() {
		t.Fatalf("unexpected relaunch args: exe=%q wantExe=%q args=%v pid=%d", gotExe, exePath, gotArgs, gotPID)
	}
	if st := uGood.Status(); st.State != "restarting" || st.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected final status: %+v", st)
	}
	updatedBytes, err := os.ReadFile(exePath)
	if err != nil || string(updatedBytes) != string(newBinary) {
		t.Fatalf("replaced binary = (%q, %v), want %q", string(updatedBytes), err, string(newBinary))
	}

	// On Windows, replaceExecutable creates <exe>.old and CleanupStaleBackup removes it.
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(exePath + ".old"); err != nil {
			t.Fatalf("expected %s.old backup on Windows: %v", exePath, err)
		}
		CleanupStaleBackup(exePath)
		if _, err := os.Stat(exePath + ".old"); !os.IsNotExist(err) {
			t.Fatalf("expected %s.old to be removed by CleanupStaleBackup, err=%v", exePath, err)
		}
	}
}

func TestDevBuildDoesNotCheckGitHub(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()

	u := New(Options{
		Enabled:           true,
		Repo:              "frontier-reapers/reapers-helper",
		CurrentVersion:    "dev",
		APIBaseURL:        srv.URL,
		AllowLoopbackHTTP: true,
		HTTPClient:        srv.Client(),
		StatePath:         filepath.Join(t.TempDir(), "state.json"),
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u.Run(ctx)
	u.CheckAndUpdate(ctx)

	if hits.Load() != 0 {
		t.Fatalf("dev build made %d network requests, want 0", hits.Load())
	}
	if st := u.Status(); st.State != "disabled" {
		t.Fatalf("status = %+v, want disabled", st)
	}
}

func TestMergeWaitPIDEnv(t *testing.T) {
	env := []string{"FOO=bar", EnvWaitPID + "=111", "BAZ=qux"}
	merged := mergeWaitPIDEnv(env, 4242)
	count := 0
	for _, kv := range merged {
		if strings.HasPrefix(kv, EnvWaitPID+"=") {
			count++
			if kv != EnvWaitPID+"=4242" {
				t.Fatalf("unexpected entry %q", kv)
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected 1 %s entry, got %d (%v)", EnvWaitPID, count, merged)
	}
}
