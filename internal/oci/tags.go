package oci

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

type semverParts struct {
	raw      string
	hasV     bool
	major    int
	minor    int
	pat      int
	segCount int
	flavor   string
}

var preReleaseTokens = []string{"rc", "alpha", "beta", "dev", "nightly", "preview"}

func parseNonNegDigits(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty numeric segment")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit character in %q", s)
		}
	}
	return strconv.Atoi(s)
}

func isPreReleaseFlavor(flavor string) bool {
	tokens := strings.FieldsFunc(flavor, func(r rune) bool {
		return r == '-' || r == '.' || r == '_'
	})
	for _, tok := range tokens {
		for _, pre := range preReleaseTokens {
			if tok == pre {
				return true
			}
			if strings.HasPrefix(tok, pre) && len(tok) > len(pre) {
				next := tok[len(pre)]
				if next >= '0' && next <= '9' {
					return true
				}
			}
		}
	}
	return false
}

func parseTagForDiscovery(t string) (semverParts, bool) {
	raw := strings.TrimSpace(t)
	if raw == "" || strings.EqualFold(raw, "latest") {
		return semverParts{}, false
	}
	hasV := strings.HasPrefix(raw, "v")
	clean := strings.TrimPrefix(raw, "v")
	flavor := ""
	if dash := strings.IndexByte(clean, '-'); dash != -1 {
		flavor = strings.ToLower(clean[dash+1:])
		if flavor == "" || isPreReleaseFlavor(flavor) {
			return semverParts{}, false
		}
		clean = clean[:dash]
	}
	segs := strings.Split(clean, ".")
	if len(segs) < 1 || len(segs) > 3 {
		return semverParts{}, false
	}
	maj, err := parseNonNegDigits(segs[0])
	if err != nil || maj >= 1990 || len(segs[0]) >= 6 {
		return semverParts{}, false
	}
	min, pat := 0, 0
	if len(segs) >= 2 {
		if min, err = parseNonNegDigits(segs[1]); err != nil {
			return semverParts{}, false
		}
	}
	if len(segs) == 3 {
		if pat, err = parseNonNegDigits(segs[2]); err != nil {
			return semverParts{}, false
		}
	}
	if len(segs) == 2 && len(segs[0]) == 2 && len(segs[1]) == 2 && maj >= 16 && maj <= 39 && segs[1][0] == '0' {
		return semverParts{}, false
	}
	return semverParts{
		raw:      raw,
		hasV:     hasV,
		major:    maj,
		minor:    min,
		pat:      pat,
		segCount: len(segs),
		flavor:   flavor,
	}, true
}

func isStrictlyNewerVersion(a, b semverParts) bool {
	if a.major != b.major {
		return a.major > b.major
	}
	if a.minor != b.minor {
		return a.minor > b.minor
	}
	return a.pat > b.pat
}

func isBetterSemverCandidate(a, b semverParts) bool {
	if a.major != b.major {
		return a.major > b.major
	}
	if a.minor != b.minor {
		return a.minor > b.minor
	}
	if a.pat != b.pat {
		return a.pat > b.pat
	}
	if a.segCount != b.segCount {
		return a.segCount > b.segCount
	}
	return a.raw > b.raw
}

// SelectNewestSemverTag selects the newest strictly-newer semver tag from tags
// that preserves currentTag's flavor suffix and v-prefix convention, skipping
// pre-release, CalVer, and :latest tags.
func SelectNewestSemverTag(currentTag string, tags []string) (string, bool) {
	cur, ok := parseTagForDiscovery(currentTag)
	if !ok {
		return "", false
	}
	var best semverParts
	foundNewer := false
	for _, candStr := range tags {
		c, ok := parseTagForDiscovery(candStr)
		if !ok || c.flavor != cur.flavor || c.hasV != cur.hasV {
			continue
		}
		if !isStrictlyNewerVersion(c, cur) {
			continue
		}
		if !foundNewer || isBetterSemverCandidate(c, best) {
			best = c
			foundNewer = true
		}
	}
	if !foundNewer {
		return "", false
	}
	return best.raw, true
}

// ReplaceTag strips any @digest suffix and replaces (or appends) the :tag after
// the last '/', preserving registry host:port colons.
func ReplaceTag(rawRef, newTag string) (string, error) {
	base := strings.TrimSpace(rawRef)
	tag := strings.TrimSpace(newTag)
	if base == "" {
		return "", fmt.Errorf("empty image reference")
	}
	if tag == "" {
		return "", fmt.Errorf("empty tag")
	}
	if at := strings.IndexByte(base, '@'); at != -1 {
		base = base[:at]
	}
	if base == "" {
		return "", fmt.Errorf("invalid image reference %q", rawRef)
	}
	slashIdx := strings.LastIndexByte(base, '/')
	if colonIdx := strings.LastIndexByte(base, ':'); colonIdx > slashIdx {
		base = base[:colonIdx]
	}
	out := base + ":" + tag
	if _, err := name.ParseReference(out); err != nil {
		return "", fmt.Errorf("invalid target reference %q: %w", out, err)
	}
	return out, nil
}

func extractExplicitTag(rawRef string) (string, bool) {
	s := strings.TrimSpace(rawRef)
	if at := strings.IndexByte(s, '@'); at != -1 {
		s = s[:at]
	}
	slashIdx := strings.LastIndexByte(s, '/')
	tail := s[slashIdx+1:]
	_, tag, ok := strings.Cut(tail, ":")
	if !ok || tag == "" {
		return "", false
	}
	return tag, true
}

// ListTags lists repository tags using the shared puller, deduplicated via singleflight.
func (c *Client) ListTags(ctx context.Context, rawRef string) ([]string, error) {
	ref, err := name.ParseReference(rawRef)
	if err != nil {
		return nil, FormatRegistryError(rawRef, nil, err)
	}
	val, err, _ := c.sf.Do("tags|"+ref.Context().Name(), func() (any, error) {
		tags, listErr := c.puller.List(ctx, ref.Context())
		if listErr != nil {
			return nil, FormatRegistryError(rawRef, ref, listErr)
		}
		return tags, nil
	})
	if err != nil {
		return nil, err
	}
	tags := val.([]string)
	return append([]string(nil), tags...), nil
}

// DiscoverLatestTag discovers the newest flavor-preserving semver tag for rawRef.
// Returns ("", false, nil) without registry calls if rawRef has no explicit semver tag.
func (c *Client) DiscoverLatestTag(ctx context.Context, rawRef string) (newRef string, found bool, err error) {
	curTag, ok := extractExplicitTag(rawRef)
	if !ok {
		return "", false, nil
	}
	if _, ok := parseTagForDiscovery(curTag); !ok {
		return "", false, nil
	}
	tags, err := c.ListTags(ctx, rawRef)
	if err != nil {
		return "", false, err
	}
	newestTag, ok := SelectNewestSemverTag(curTag, tags)
	if !ok {
		return "", false, nil
	}
	newRef, err = ReplaceTag(rawRef, newestTag)
	if err != nil {
		return "", false, err
	}
	return newRef, true, nil
}
