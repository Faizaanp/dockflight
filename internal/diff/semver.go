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

// parseStrictMajor extracts major version from tags like "17", "17.4-alpine", "v3.3.1" while rejecting CalVer (>= 1990).
func parseStrictMajor(tag string) (int, bool) {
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
	return maj, true
}
