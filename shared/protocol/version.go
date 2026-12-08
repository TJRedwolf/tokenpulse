package protocol

import (
	"strconv"
	"strings"
)

type semver struct {
	major int
	minor int
	patch int
	pre   []string
}

// NormalizeVersion trims surrounding whitespace and a leading 'v' or 'V' prefix.
func NormalizeVersion(v string) string {
	s := strings.TrimSpace(v)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	return s
}

func parseSemver(v string) (semver, bool) {
	s := NormalizeVersion(v)
	if s == "" {
		return semver{}, false
	}

	// Build metadata (+...) does not affect version precedence per SemVer 2.0.0.
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
		if s == "" {
			return semver{}, false
		}
	}

	var preParts []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		s = s[:idx]
		if preStr == "" {
			return semver{}, false
		}
		preParts = strings.Split(preStr, ".")
		for _, p := range preParts {
			if p == "" {
				return semver{}, false
			}
		}
	}

	core := strings.Split(s, ".")
	if len(core) != 3 {
		return semver{}, false
	}

	major, ok := parseDigits(core[0])
	if !ok {
		return semver{}, false
	}
	minor, ok := parseDigits(core[1])
	if !ok {
		return semver{}, false
	}
	patch, ok := parseDigits(core[2])
	if !ok {
		return semver{}, false
	}

	return semver{
		major: major,
		minor: minor,
		patch: patch,
		pre:   preParts,
	}, true
}

func parseDigits(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func comparePrerelease(a, b []string) int {
	// Release version (no prerelease) has higher precedence than prerelease.
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	if len(a) == 0 {
		return 1
	}
	if len(b) == 0 {
		return -1
	}

	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for i := 0; i < limit; i++ {
		if a[i] == b[i] {
			continue
		}
		aNum, aIsNum := parseDigits(a[i])
		bNum, bIsNum := parseDigits(b[i])
		switch {
		case aIsNum && bIsNum:
			if aNum < bNum {
				return -1
			}
			return 1
		case aIsNum && !bIsNum:
			// Numeric identifiers always have lower precedence than non-numeric.
			return -1
		case !aIsNum && bIsNum:
			return 1
		default:
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}

	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// CompareVersions compares two version strings using SemVer 2.0.0 precedence.
// Returns -1 if a < b, 0 if a == b, and 1 if a > b.
// Non-semver values (such as "dev" or empty strings) are treated as lower than any valid semver.
func CompareVersions(a, b string) int {
	va, okA := parseSemver(a)
	vb, okB := parseSemver(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}

	if va.major != vb.major {
		if va.major < vb.major {
			return -1
		}
		return 1
	}
	if va.minor != vb.minor {
		if va.minor < vb.minor {
			return -1
		}
		return 1
	}
	if va.patch != vb.patch {
		if va.patch < vb.patch {
			return -1
		}
		return 1
	}
	return comparePrerelease(va.pre, vb.pre)
}

// IsNewerVersion reports whether latest represents a strictly newer version than current.
func IsNewerVersion(latest, current string) bool {
	return CompareVersions(latest, current) > 0
}
