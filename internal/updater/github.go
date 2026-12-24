package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	defaultGitHubAPIBase = "https://api.github.com"
	maxReleaseJSONBytes  = 2 * 1024 * 1024
	maxChecksumBytes     = 1 * 1024 * 1024
	maxRedirects         = 10
)

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	HTMLURL    string        `json:"html_url"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// AssetName returns the expected GitHub Release asset name for the target OS and architecture.
func AssetName(goos, goarch string) string {
	if goos == "windows" {
		return fmt.Sprintf("reapers-helper-windows-%s.exe", goarch)
	}
	return fmt.Sprintf("reapers-helper-%s-%s", goos, goarch)
}

func newSafeHTTPClient(base *http.Client, allowLoopbackHTTP bool) *http.Client {
	var cloned http.Client
	if base != nil {
		cloned = *base
	} else {
		cloned.Timeout = 2 * time.Minute
	}
	if cloned.Timeout <= 0 {
		cloned.Timeout = 2 * time.Minute
	}

	origCheckRedirect := cloned.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if err := validateURL(req.URL.String(), allowLoopbackHTTP); err != nil {
			return fmt.Errorf("blocked redirect target: %w", err)
		}
		if origCheckRedirect != nil {
			return origCheckRedirect(req, via)
		}
		return nil
	}
	return &cloned
}

func validateURL(rawURL string, allowLoopbackHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("invalid URL %q", rawURL)
	}
	if u.User != nil {
		return errors.New("credentials in URL are not allowed")
	}

	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("missing host in URL %q", rawURL)
	}

	switch scheme {
	case "https":
		if isAllowedGitHubHost(host) || (allowLoopbackHTTP && isLoopbackHost(host)) {
			return nil
		}
		return fmt.Errorf("disallowed host %q", host)
	case "http":
		if allowLoopbackHTTP && isLoopbackHost(host) {
			return nil
		}
		return fmt.Errorf("insecure http URL not allowed for host %q", host)
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

func isAllowedGitHubHost(host string) bool {
	switch host {
	case "api.github.com", "github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return true
	}
	if strings.HasSuffix(host, ".githubusercontent.com") && len(host) > len(".githubusercontent.com") {
		prefix := strings.TrimSuffix(host, ".githubusercontent.com")
		return !strings.HasPrefix(prefix, ".") && !strings.HasSuffix(prefix, ".") && !strings.Contains(prefix, "..")
	}
	return false
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type releaseFetchResult struct {
	release     githubRelease
	etag        string
	notModified bool
}

func fetchLatestRelease(
	ctx context.Context,
	client *http.Client,
	apiBaseURL string,
	repo string,
	currentVersion string,
	etag string,
	allowLoopbackHTTP bool,
) (releaseFetchResult, error) {
	if apiBaseURL == "" {
		apiBaseURL = defaultGitHubAPIBase
	}
	endpoint := strings.TrimRight(apiBaseURL, "/") + "/repos/" + repo + "/releases/latest"
	if err := validateURL(endpoint, allowLoopbackHTTP); err != nil {
		return releaseFetchResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return releaseFetchResult{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "reapers-helper/"+currentVersion)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := client.Do(req)
	if err != nil {
		return releaseFetchResult{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return releaseFetchResult{
			etag:        etag,
			notModified: true,
		}, nil
	}
	if resp.StatusCode != http.StatusOK {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return releaseFetchResult{}, fmt.Errorf("github releases API returned %s: %s", resp.Status, strings.TrimSpace(string(bodySnippet)))
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSONBytes+1))
	if err != nil {
		return releaseFetchResult{}, err
	}
	if len(raw) > maxReleaseJSONBytes {
		return releaseFetchResult{}, errors.New("github release response exceeded size limit")
	}

	var rel githubRelease
	if err := json.Unmarshal(raw, &rel); err != nil {
		return releaseFetchResult{}, fmt.Errorf("decode github release: %w", err)
	}
	if rel.Draft || rel.Prerelease {
		return releaseFetchResult{}, errors.New("latest release is draft or prerelease")
	}
	return releaseFetchResult{
		release: rel,
		etag:    strings.TrimSpace(resp.Header.Get("ETag")),
	}, nil
}

// errUnsignedRelease is returned when release metadata cannot be authenticated.
var errUnsignedRelease = errors.New("release checksums are not signed by a trusted release key")

func fetchLimited(ctx context.Context, client *http.Client, rawURL, currentVersion string, allowLoopbackHTTP bool) ([]byte, error) {
	if err := validateURL(rawURL, allowLoopbackHTTP); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "reapers-helper/"+currentVersion)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download returned %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxChecksumBytes {
		return nil, errors.New("download exceeded size limit")
	}
	return raw, nil
}

// fetchChecksum downloads SHA256SUMS.txt and its detached Ed25519 signature, verifies the
// signature against the trusted release key, and only then extracts the asset hash.
func fetchChecksum(
	ctx context.Context,
	client *http.Client,
	checksumURL string,
	sigURL string,
	assetName string,
	pub ed25519.PublicKey,
	currentVersion string,
	allowLoopbackHTTP bool,
) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errUnsignedRelease
	}
	sums, err := fetchLimited(ctx, client, checksumURL, currentVersion, allowLoopbackHTTP)
	if err != nil {
		return "", fmt.Errorf("checksum %w", err)
	}
	sig, err := fetchLimited(ctx, client, sigURL, currentVersion, allowLoopbackHTTP)
	if err != nil {
		return "", fmt.Errorf("signature %w", err)
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, sums, sig) {
		return "", errUnsignedRelease
	}
	return parseChecksum(sums, assetName, false)
}

func parseChecksum(content []byte, assetName string, allowBare bool) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(content))
	var lines []string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}

	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if !isValidSHA256Hex(digest) {
			continue
		}
		if len(fields) == 1 {
			if allowBare && len(lines) == 1 {
				return digest, nil
			}
			continue
		}
		rawName := strings.TrimPrefix(fields[1], "*")
		rawName = strings.ReplaceAll(rawName, "\\", "/")
		if path.Base(rawName) == assetName {
			return digest, nil
		}
	}
	return "", fmt.Errorf("sha256 checksum for %q not found", assetName)
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
