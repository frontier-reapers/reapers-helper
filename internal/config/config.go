// Package config loads runtime settings from defaults and environment variables.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultOrigin is the production Reapers Arsenal origin.
	DefaultOrigin = "https://arsenal.reapers.win"

	// DefaultProgramName is the GhostProtocol pairing identifier for Reapers Helper.
	DefaultProgramName = "reapers-helper"

	// DefaultGhostScopes requests the minimal read-only GhostProtocol scope.
	DefaultGhostScopes = "observe"

	// DefaultServer is the default EVE Frontier server directory name.
	DefaultServer = "stillness"

	// DefaultPollInterval is the low-frequency sync cadence when the EVE Frontier client is running.
	DefaultPollInterval = 45 * time.Second

	// DefaultClientCheckInterval is the cadence for checking whether exefile.exe is running.
	DefaultClientCheckInterval = 15 * time.Second

	// MinPollInterval prevents accidental high-frequency polling against local CLI or API rate limits.
	MinPollInterval = 15 * time.Second

	// DefaultUpdateRepo is the GitHub owner/repository checked for official releases.
	DefaultUpdateRepo = "frontier-reapers/reapers-helper"

	// DefaultUpdateCheckInterval is the cadence for checking GitHub Releases for updates.
	DefaultUpdateCheckInterval = 4 * time.Hour

	// MinUpdateCheckInterval enforces checking GitHub Releases at most once every 4 hours.
	MinUpdateCheckInterval = 4 * time.Hour
)

// EnvOrigin overrides the Reapers Arsenal API origin for development or staging.
const (
	EnvOrigin                = "REAPERS_ARSENAL_ORIGIN"
	EnvPollSeconds           = "REAPERS_HELPER_POLL_SECONDS"
	EnvClientCheckSeconds    = "REAPERS_HELPER_CLIENT_CHECK_SECONDS"
	EnvGhostCLI              = "GHOSTPROTOCOL_CLI"
	EnvServer                = "EVE_FRONTIER_SERVER"
	EnvAutoUpdate            = "REAPERS_HELPER_AUTO_UPDATE"
	EnvUpdateIntervalSeconds = "REAPERS_HELPER_UPDATE_INTERVAL_SECONDS"
	EnvUpdateRepo            = "REAPERS_HELPER_UPDATE_REPO"
	EnvMinimizeToTray        = "REAPERS_HELPER_MINIMIZE_TO_TRAY"
)

// Config holds validated runtime configuration for Reapers Helper.
type Config struct {
	Origin              string
	ProgramName         string
	GhostScopes         string
	GhostCLI            string
	Server              string
	PollInterval        time.Duration
	ClientCheckInterval time.Duration
	AutoUpdate          bool
	UpdateCheckInterval time.Duration
	UpdateRepo          string
	MinimizeToTray      bool
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom reads and validates configuration from an injected env lookup function.
func LoadFrom(getenv func(string) string) (Config, error) {
	originRaw := strings.TrimSpace(getenv(EnvOrigin))
	if originRaw == "" {
		originRaw = DefaultOrigin
	}
	origin, err := ValidateOrigin(originRaw)
	if err != nil {
		return Config{}, err
	}

	pollInterval, err := parseDurationSeconds(getenv(EnvPollSeconds), DefaultPollInterval, MinPollInterval, EnvPollSeconds)
	if err != nil {
		return Config{}, err
	}
	checkInterval, err := parseDurationSeconds(getenv(EnvClientCheckSeconds), DefaultClientCheckInterval, 5*time.Second, EnvClientCheckSeconds)
	if err != nil {
		return Config{}, err
	}

	server := strings.ToLower(strings.TrimSpace(getenv(EnvServer)))
	if server == "" {
		server = DefaultServer
	}

	autoUpdate, err := parseBool(getenv(EnvAutoUpdate), true, EnvAutoUpdate)
	if err != nil {
		return Config{}, err
	}
	updateInterval, err := parseDurationSeconds(getenv(EnvUpdateIntervalSeconds), DefaultUpdateCheckInterval, MinUpdateCheckInterval, EnvUpdateIntervalSeconds)
	if err != nil {
		return Config{}, err
	}
	updateRepoRaw := strings.TrimSpace(getenv(EnvUpdateRepo))
	if updateRepoRaw == "" {
		updateRepoRaw = DefaultUpdateRepo
	}
	updateRepo, err := ValidateUpdateRepo(updateRepoRaw)
	if err != nil {
		return Config{}, err
	}
	minimizeToTray, err := parseBool(getenv(EnvMinimizeToTray), true, EnvMinimizeToTray)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Origin:              origin,
		ProgramName:         DefaultProgramName,
		GhostScopes:         DefaultGhostScopes,
		GhostCLI:            strings.TrimSpace(getenv(EnvGhostCLI)),
		Server:              server,
		PollInterval:        pollInterval,
		ClientCheckInterval: checkInterval,
		AutoUpdate:          autoUpdate,
		UpdateCheckInterval: updateInterval,
		UpdateRepo:          updateRepo,
		MinimizeToTray:      minimizeToTray,
	}, nil
}

// ValidateOrigin enforces HTTPS for remote origins and allows HTTP only on loopback hosts for local development.
func ValidateOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid %s: must be a valid origin URL", EnvOrigin)
	}
	if u.User != nil {
		return "", fmt.Errorf("invalid %s: credentials in URL are not allowed", EnvOrigin)
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("invalid %s: origin must not include a path, query, or fragment", EnvOrigin)
	}

	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
		// Always allowed.
	case "http":
		if !isLoopbackHost(host) {
			return "", fmt.Errorf("invalid %s: http is only permitted for loopback development hosts", EnvOrigin)
		}
	default:
		return "", fmt.Errorf("invalid %s: unsupported scheme %q", EnvOrigin, u.Scheme)
	}

	return scheme + "://" + u.Host, nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseDurationSeconds(raw string, fallback, minVal time.Duration, name string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	secs, err := strconv.Atoi(trimmed)
	if err != nil || secs <= 0 {
		return 0, fmt.Errorf("invalid %s: must be a positive integer number of seconds", name)
	}
	d := time.Duration(secs) * time.Second
	if d < minVal {
		d = minVal
	}
	return d, nil
}

func parseBool(raw string, fallback bool, name string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return fallback, nil
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid %s: must be true/false or 1/0", name)
	}
}

// ValidateUpdateRepo verifies that repo is a safe GitHub "owner/repo" identifier.
func ValidateUpdateRepo(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || !isValidRepoSegment(parts[0]) || !isValidRepoSegment(parts[1]) {
		return "", fmt.Errorf("invalid %s: must be owner/repo", EnvUpdateRepo)
	}
	return trimmed, nil
}

func isValidRepoSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}
