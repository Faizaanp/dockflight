package diff

import (
	"strconv"
	"strings"
)

var statefulDBAllowlist = map[string]bool{
	"postgres":      true,
	"mysql":         true,
	"mariadb":       true,
	"mongo":         true,
	"redis":         true,
	"valkey":        true,
	"elasticsearch": true,
	"opensearch":    true,
}

func normalizeRepoIdentity(snap *ImageSnapshot) string {
	if snap.Repository != "" {
		return strings.ToLower(snap.Repository)
	}
	ref := snap.Ref
	if idx := strings.Index(ref, "@"); idx != -1 {
		ref = ref[:idx]
	}
	slashIdx := strings.LastIndex(ref, "/")
	if colonIdx := strings.LastIndex(ref, ":"); colonIdx > slashIdx {
		ref = ref[:colonIdx]
	}
	if !strings.Contains(ref, "/") {
		return "library/" + strings.ToLower(ref)
	}
	return strings.ToLower(ref)
}

func isStatefulDatabaseRepo(repo string) bool {
	lower := strings.ToLower(repo)
	if idx := strings.LastIndex(lower, "/"); idx != -1 {
		lower = lower[idx+1:]
	}
	return statefulDBAllowlist[lower]
}

var yymmCalVerRepos = map[string]bool{
	"ubuntu":  true,
	"kubuntu": true,
	"xubuntu": true,
	"lubuntu": true,
	"pop-os":  true,
}

func isKnownYYMMCalVerRepo(repo string) bool {
	lower := strings.ToLower(repo)
	if idx := strings.LastIndex(lower, "/"); idx != -1 {
		lower = lower[idx+1:]
	}
	return yymmCalVerRepos[lower]
}

// parseStrictMajor extracts major version from tags like "17", "17.4-alpine", "v3.3.1" while rejecting CalVer (>= 1990).
func parseStrictMajor(tag string) (int, bool) {
	return parseStrictMajorForRepo("", tag)
}

func parseStrictMajorForRepo(repo, tag string) (int, bool) {
	t := strings.TrimSpace(tag)
	if t == "" || t == "latest" {
		return 0, false
	}
	t = strings.TrimPrefix(strings.TrimPrefix(t, "v"), "V")
	if dash := strings.IndexByte(t, '-'); dash != -1 {
		t = t[:dash]
	}
	parts := strings.Split(t, ".")
	if len(parts) == 0 || parts[0] == "" {
		return 0, false
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 || maj >= 1990 {
		return 0, false // Reject CalVer years like 2025.12 -> 2026.01
	}
	// Reject compact CalVer like 20260101
	if len(parts[0]) >= 6 {
		return 0, false
	}
	// Reject 2-digit-year CalVer:
	// - Zero-padded 2-digit month (e.g. 24.04, 26.04) is never valid SemVer.
	// - Months 10-12 (e.g. 24.10) are rejected only for known YY.MM CalVer repos (e.g. ubuntu),
	//   so SemVer tags like 17.10 or 20.10 are NOT falsely skipped.
	if len(parts) == 2 && len(parts[0]) == 2 && len(parts[1]) == 2 && maj >= 16 && maj <= 39 {
		if month, mErr := strconv.Atoi(parts[1]); mErr == nil && month >= 1 && month <= 12 {
			if parts[1][0] == '0' || isKnownYYMMCalVerRepo(repo) {
				return 0, false
			}
		}
	}
	return maj, true
}
