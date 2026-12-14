package protocol

import (
	"strconv"
	"strings"
)

type semver struct {
	major      int
	minor      int
	patch      int
	pre        []string
	gitCommits int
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

	s, gitCommits := stripGitDescribeSuffix(s)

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
		major:      major,
		minor:      minor,
		patch:      patch,
		pre:        preParts,
		gitCommits: gitCommits,
	}, true
}

// stripGitDescribeSuffix peels a trailing git-describe suffix such as
// "-7-gbea47d7", "-3-gf91d951-dirty", or "-dirty" so source builds ahead of a
// tagged release are not misclassified as SemVer pre-releases older than that tag.
func stripGitDescribeSuffix(s string) (string, int) {
	base := s
	if strings.HasSuffix(base, "-dirty") && len(base) > len("-dirty") {
		base = base[:len(base)-len("-dirty")]
	}

	lastDash := strings.LastIndexByte(base, '-')
	if lastDash <= 0 {
		return base, 0
	}
	hashPart := base[lastDash+1:]
	if len(hashPart) < 5 || (hashPart[0] != 'g' && hashPart[0] != 'G') || !isHexString(hashPart[1:]) {
		return base, 0
	}

	beforeHash := base[:lastDash]
	prevDash := strings.LastIndexByte(beforeHash, '-')
	if prevDash <= 0 {
		return base, 0
	}
	commits, ok := parseDigits(beforeHash[prevDash+1:])
	if !ok || commits <= 0 {
		return base, 0
	}

	return beforeHash[:prevDash], commits
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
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
	if cmp := comparePrerelease(va.pre, vb.pre); cmp != 0 {
		return cmp
	}
	if va.gitCommits < vb.gitCommits {
		return -1
	}
	if va.gitCommits > vb.gitCommits {
		return 1
	}
	return 0
}

// IsNewerVersion reports whether latest represents a strictly newer version than current.
func IsNewerVersion(latest, current string) bool {
	return CompareVersions(latest, current) > 0
}
