package releases

import (
	"net/url"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

var fallbackGitHubRepos = map[string]string{
	"library/redis":            "redis/redis",
	"library/valkey":           "valkey-io/valkey",
	"library/traefik":          "traefik/traefik",
	"library/caddy":            "caddyserver/caddy",
	"grafana/grafana":          "grafana/grafana",
	"immich-app/immich-server": "immich-app/immich",
}

// ResolveGitHubRepo extracts "owner/repo" from org.opencontainers.image.source
// or the curated fallback map for top official images lacking OCI source labels.
func ResolveGitHubRepo(snap *diff.ImageSnapshot) (string, bool) {
	if snap == nil {
		return "", false
	}

	if src := strings.TrimSpace(snap.Labels["org.opencontainers.image.source"]); src != "" {
		if u, err := url.Parse(src); err == nil && strings.EqualFold(u.Host, "github.com") {
			p := strings.Trim(u.Path, "/")
			p = strings.TrimSuffix(p, ".git")
			p = strings.Trim(p, "/")
			parts := strings.Split(p, "/")
			if len(parts) >= 2 && isValidGitHubSegment(parts[0]) && isValidGitHubSegment(parts[1]) {
				return parts[0] + "/" + parts[1], true
			}
		}
	}

	repo, ok := fallbackGitHubRepos[strings.ToLower(strings.TrimSpace(snap.Repository))]
	return repo, ok
}

func isValidGitHubSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}
