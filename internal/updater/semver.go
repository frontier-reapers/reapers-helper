// Package updater implements a 4-hour rate-limited GitHub Releases self-updater
// with SHA-256 checksum verification for Windows, macOS, and Linux binaries.
package updater

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver represents a parsed semantic version tag (without leading "v").
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

// String formats the semantic version with a leading "v".
func (v Semver) String() string {
	base := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		return base + "-" + v.Prerelease
	}
	return base
}

// ParseSemver parses a semantic version string such as "v1.2.3" or "1.2.3-rc.1".
// Build metadata ("+...") is ignored for version ordering.
func ParseSemver(raw string) (Semver, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return Semver{}, fmt.Errorf("empty version")
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}

	var prerelease string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		prerelease = s[idx+1:]
		if prerelease == "" {
			return Semver{}, fmt.Errorf("empty prerelease in version %q", raw)
		}
		s = s[:idx]
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, fmt.Errorf("invalid semver %q: expected MAJOR.MINOR.PATCH", raw)
	}

	major, err := parseVersionPart(parts[0])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid major version in %q: %w", raw, err)
	}
	minor, err := parseVersionPart(parts[1])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid minor version in %q: %w", raw, err)
	}
	patch, err := parseVersionPart(parts[2])
	if err != nil {
		return Semver{}, fmt.Errorf("invalid patch version in %q: %w", raw, err)
	}

	return Semver{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: prerelease,
	}, nil
}

func parseVersionPart(part string) (int, error) {
	if part == "" {
		return 0, fmt.Errorf("empty number")
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, fmt.Errorf("leading zero in %q", part)
	}
	for i := 0; i < len(part); i++ {
		if part[i] < '0' || part[i] > '9' {
			return 0, fmt.Errorf("non-digit character in %q", part)
		}
	}
	return strconv.Atoi(part)
}

// IsNewer reports whether candidate is a stable semantic version strictly newer than current.
// Prerelease candidates always return false so users are never auto-updated to unstable releases.
func IsNewer(candidate, current string) (bool, error) {
	cur, err := ParseSemver(current)
	if err != nil {
		return false, err
	}
	cand, err := ParseSemver(candidate)
	if err != nil {
		return false, err
	}
	if cand.Prerelease != "" {
		return false, nil
	}

	if cand.Major != cur.Major {
		return cand.Major > cur.Major, nil
	}
	if cand.Minor != cur.Minor {
		return cand.Minor > cur.Minor, nil
	}
	if cand.Patch != cur.Patch {
		return cand.Patch > cur.Patch, nil
	}
	// A stable release (cand.Prerelease == "") is newer than a prerelease of the same tuple.
	return cur.Prerelease != "", nil
}
