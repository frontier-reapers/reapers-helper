package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxBinaryBytes = 128 * 1024 * 1024

func resolveExecutablePath(override string) (string, error) {
	exe := strings.TrimSpace(override)
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return "", fmt.Errorf("resolve executable path: %w", err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return filepath.Abs(exe)
}

func stagingPattern(goos string) string {
	if goos == "windows" {
		return "reapers-helper-update-*.exe"
	}
	return "reapers-helper-update-*.tmp"
}

func downloadAndVerify(
	ctx context.Context,
	client *http.Client,
	downloadURL string,
	expectedSHA256 string,
	destDir string,
	goos string,
	currentVersion string,
	allowLoopbackHTTP bool,
) (string, error) {
	expectedLower := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if !isValidSHA256Hex(expectedLower) {
		return "", errors.New("invalid expected sha256 checksum")
	}
	if err := validateURL(downloadURL, allowLoopbackHTTP); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "reapers-helper/"+currentVersion)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asset download returned %s", resp.Status)
	}

	tmp, err := os.CreateTemp(destDir, stagingPattern(goos))
	if err != nil {
		return "", fmt.Errorf("create staging file in %q: %w", destDir, err)
	}
	stagedPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(stagedPath)
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBinaryBytes+1)
	written, err := io.Copy(tmp, io.TeeReader(limited, hasher))
	if err != nil {
		cleanup()
		return "", fmt.Errorf("download update binary: %w", err)
	}
	if written == 0 {
		cleanup()
		return "", errors.New("downloaded update binary is empty")
	}
	if written > maxBinaryBytes {
		cleanup()
		return "", fmt.Errorf("downloaded update binary exceeded %d bytes", maxBinaryBytes)
	}

	actualHex := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedLower)) != 1 {
		cleanup()
		return "", fmt.Errorf("checksum mismatch: got %s, want %s", actualHex, expectedLower)
	}

	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("flush staged binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return "", fmt.Errorf("close staged binary: %w", err)
	}
	return stagedPath, nil
}
