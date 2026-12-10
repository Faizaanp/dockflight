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

func normalizeRegistryHost(reg string) string {
	r := strings.ToLower(strings.TrimSpace(reg))
	switch r {
	case "", "docker.io", "index.docker.io", "registry-1.docker.io":
		return ""
	default:
		return r
	}
}

func normalizeRepoIdentity(snap *ImageSnapshot) string {
	reg := normalizeRegistryHost(snap.Registry)
	repo := strings.ToLower(strings.TrimSpace(snap.Repository))
	if repo == "" {
		ref := snap.Ref
		if idx := strings.Index(ref, "@"); idx != -1 {
			ref = ref[:idx]
		}
		slashIdx := strings.LastIndex(ref, "/")
		if colonIdx := strings.LastIndex(ref, ":"); colonIdx > slashIdx {
			ref = ref[:colonIdx]
		}
		if !strings.Contains(ref, "/") {
			repo = "library/" + strings.ToLower(ref)
		} else {
			first, rest, _ := strings.Cut(ref, "/")
			if strings.ContainsAny(first, ".:") || first == "localhost" {
				if reg == "" {
					reg = normalizeRegistryHost(first)
				}
				repo = strings.ToLower(rest)
			} else {
				repo = strings.ToLower(ref)
			}
		}
	}
	if reg != "" {
		return reg + "/" + repo
	}
	return repo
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
	// Reject 2-digit-year CalVer (including 3-part forms like 24.04.1):
	// - Zero-padded 2-digit month (e.g. 24.04, 24.04.1, 26.04) is never valid SemVer.
	// - Months 10-12 (e.g. 24.10, 24.10.1) are rejected only for known YY.MM CalVer repos (e.g. ubuntu),
	//   so SemVer tags like 17.10 or 20.10 are NOT falsely skipped.
	if len(parts) >= 2 && len(parts[0]) == 2 && len(parts[1]) == 2 && maj >= 16 && maj <= 39 {
		if month, mErr := strconv.Atoi(parts[1]); mErr == nil && month >= 1 && month <= 12 {
			if parts[1][0] == '0' || isKnownYYMMCalVerRepo(repo) {
				return 0, false
			}
		}
	}
	return maj, true
}

// extractSnapshotMajor resolves the image major version from its tag first,
// falling back to OCI version labels or standard DB version ENV vars when the
// tag is floating/non-numeric (e.g. mariadb:lts -> 11).
func extractSnapshotMajor(repo string, snap *ImageSnapshot) (int, bool) {
	if snap == nil {
		return 0, false
	}
	if maj, ok := parseStrictMajorForRepo(repo, snap.Tag); ok {
		return maj, true
	}
	// If the tag starts with a digit (e.g. CalVer like 2025.12 or 24.04.1), do not override
	// the intentional CalVer skip with env/label heuristics.
	trimmedTag := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(snap.Tag), "v"), "V")
	if len(trimmedTag) > 0 && trimmedTag[0] >= '0' && trimmedTag[0] <= '9' {
		return 0, false
	}
	// Fallback 1: OCI org.opencontainers.image.version label
	if v := strings.TrimSpace(snap.Labels["org.opencontainers.image.version"]); v != "" {
		if maj, ok := parseVersionStringMajor(repo, v); ok {
			return maj, true
		}
	}
	// Fallback 2: well-known stateful DB ENV vars (PG_MAJOR, MARIADB_VERSION, MYSQL_MAJOR, etc.)
	if isStatefulDatabaseRepo(repo) {
		for _, k := range []string{
			"PG_MAJOR", "PG_VERSION",
			"MARIADB_MAJOR", "MARIADB_VERSION",
			"MYSQL_MAJOR", "MYSQL_VERSION",
			"MONGO_MAJOR", "MONGO_VERSION",
			"REDIS_VERSION", "VALKEY_VERSION",
			"ELASTIC_VERSION", "OPENSEARCH_VERSION",
		} {
			if v := strings.TrimSpace(snap.Env[k]); v != "" {
				if maj, ok := parseVersionStringMajor(repo, v); ok {
					return maj, true
				}
			}
		}
	}
	return 0, false
}

func parseVersionStringMajor(repo, raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	// Strip Debian package epoch prefix like "1:11.4.5+maria~ubu2404"
	if colon := strings.IndexByte(s, ':'); colon != -1 && colon < 4 {
		if _, err := strconv.Atoi(s[:colon]); err == nil {
			s = s[colon+1:]
		}
	}
	if plus := strings.IndexByte(s, '+'); plus != -1 {
		s = s[:plus]
	}
	return parseStrictMajorForRepo(repo, s)
}
