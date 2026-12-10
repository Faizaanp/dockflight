package releases

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/faizaanp/dockflight/internal/diff"
)

const defaultAPIBaseURL = "https://api.github.com"

var breakingKeywords = []string{
	"breaking change",
	"breaking changes",
	"breaking:",
	"incompatible",
	"migration required",
	"migration guide",
	"upgrade guide",
	"removed support",
	"removed in",
	"deprecated and removed",
}

var flavorSuffixRe = regexp.MustCompile(`(?i)(?:-\d+(?:\.\d+)*-(?:alpine|bookworm|bullseye|buster|trixie|jammy|noble|focal|debian|ubuntu|slim)|-(?:alpine(?:\d+(?:\.\d+)*)?|bookworm|bullseye|buster|trixie|jammy|noble|focal|debian|ubuntu|slim|ubi\d*|fips))$`)

// ScannerOptions configures the advisory GitHub release-notes scanner.
type ScannerOptions struct {
	APIBaseURL string
	Token      string
	Timeout    time.Duration
}

// Scanner queries GitHub Releases for advisory breaking-change signals.
type Scanner struct {
	baseURL string
	token   string
	client  *http.Client
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// NewScanner constructs a concurrency-safe Scanner with defaults for APIBaseURL, Token, and Timeout.
func NewScanner(opts ScannerOptions) *Scanner {
	baseURL := strings.TrimRight(opts.APIBaseURL, "/")
	if baseURL == "" {
		baseURL = defaultAPIBaseURL
	}
	token := opts.Token
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &Scanner{
		baseURL: baseURL,
		token:   token,
		client:  &http.Client{Timeout: timeout},
	}
}

// Scan fetches recent GitHub releases and emits strictly INFO or MEDIUM advisory
// findings (never fails CLI on network/API error or missing metadata).
func (s *Scanner) Scan(ctx context.Context, oldSnap, newSnap *diff.ImageSnapshot, spec *diff.ServiceSpec) []diff.Finding {
	if s == nil || newSnap == nil {
		return nil
	}
	ownerRepo, ok := ResolveGitHubRepo(newSnap)
	if !ok || newSnap.Tag == "" || (oldSnap != nil && newSnap.Tag == oldSnap.Tag) {
		return nil
	}

	reqURL := fmt.Sprintf("%s/repos/%s/releases?per_page=100", s.baseURL, ownerRepo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dockflight")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var rels []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rels); err != nil {
		return nil
	}

	matched := selectRelease(rels, newSnap.Tag)
	if matched == nil {
		matched = s.fetchReleaseByTag(ctx, ownerRepo, newSnap.Tag)
	}
	if matched == nil || strings.TrimSpace(matched.Body) == "" {
		return nil
	}

	lowerBody := strings.ToLower(matched.Body)
	hasBreaking := false
	for _, kw := range breakingKeywords {
		if strings.Contains(lowerBody, kw) {
			hasBreaking = true
			break
		}
	}

	var mentioned []string
	if spec != nil {
		var envKeys []string
		for k := range spec.ContainerEnvKeys {
			if len(k) >= 4 {
				envKeys = append(envKeys, k)
			}
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			if containsIdentifier(matched.Body, k) {
				mentioned = append(mentioned, "env `"+k+"`")
			}
		}

		mountSeen := make(map[string]bool)
		var mountTargets []string
		for _, m := range spec.Mounts {
			if len(m.Target) >= 4 && !mountSeen[m.Target] {
				mountSeen[m.Target] = true
				mountTargets = append(mountTargets, m.Target)
			}
		}
		sort.Strings(mountTargets)
		for _, target := range mountTargets {
			if containsPathToken(matched.Body, target) {
				mentioned = append(mentioned, "mount `"+target+"`")
			}
		}

		cmdFlagSeen := make(map[string]bool)
		var cmdFlags []string
		for _, tok := range extractCommandFlagIdentifiers(spec.CommandArgs) {
			if !cmdFlagSeen[tok] {
				cmdFlagSeen[tok] = true
				cmdFlags = append(cmdFlags, tok)
			}
		}
		sort.Strings(cmdFlags)
		for _, flag := range cmdFlags {
			if containsIdentifier(matched.Body, flag) {
				mentioned = append(mentioned, "command flag `"+flag+"`")
			}
		}
	}

	if !hasBreaking && len(mentioned) == 0 {
		return nil
	}

	sev := diff.SeverityInfo
	if hasBreaking && len(mentioned) > 0 {
		sev = diff.SeverityMedium
	}

	summary := "Upstream release notes mention configured service settings"
	if hasBreaking {
		summary = "Upstream release notes flag potential breaking changes"
	}

	var evidence []string
	if hasBreaking {
		evidence = append(evidence, fmt.Sprintf("Release %s notes contain breaking-change keywords (%s)", matched.TagName, matched.HTMLURL))
	}
	if len(mentioned) > 0 {
		evidence = append(evidence, "Release notes mention your configured "+strings.Join(mentioned, ", "))
	}

	oldRef := ""
	if oldSnap != nil {
		oldRef = oldSnap.Ref
	}
	svc := ""
	if spec != nil {
		svc = spec.Name
	}

	return []diff.Finding{
		{
			RuleID:   "RELEASE_NOTES_ADVISORY",
			Severity: sev,
			Service:  svc,
			OldRef:   oldRef,
			NewRef:   newSnap.Ref,
			Summary:  summary,
			Evidence: evidence,
			Impact:   "Advisory signal from upstream changelog; verify application-level changes before deploying.",
			Fix:      "Read full release notes: " + matched.HTMLURL,
			DocsURL:  diff.DocsURLFor("RELEASE_NOTES_ADVISORY"),
		},
	}
}

func (s *Scanner) fetchReleaseByTag(ctx context.Context, ownerRepo, rawTag string) *ghRelease {
	norm := normalizeTag(rawTag)
	if norm == "" || norm == "latest" {
		return nil
	}
	candidates := []string{"v" + norm, norm}
	if strings.HasPrefix(rawTag, "v") || strings.HasPrefix(rawTag, "V") {
		candidates = []string{rawTag, "v" + norm, norm}
	}
	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		if cand == "" || seen[cand] {
			continue
		}
		seen[cand] = true
		reqURL := fmt.Sprintf("%s/repos/%s/releases/tags/%s", s.baseURL, ownerRepo, cand)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "dockflight")
		if s.token != "" {
			req.Header.Set("Authorization", "Bearer "+s.token)
		}
		resp, err := s.client.Do(req)
		if err != nil {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			continue
		}
		var rel ghRelease
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel)
		resp.Body.Close()
		if decErr == nil && !rel.Draft && (!rel.Prerelease || isPrereleaseTag(rawTag)) && strings.TrimSpace(rel.Body) != "" {
			return &rel
		}
	}
	return nil
}

// extractCommandFlagIdentifiers extracts flag/option names (never values) from Compose command args.
// For example, "--providers.docker.swarmMode=true" yields "providers.docker.swarmMode" and "swarmMode".
func extractCommandFlagIdentifiers(args []string) []string {
	var out []string
	for _, a := range args {
		tok := strings.TrimSpace(a)
		if !strings.HasPrefix(tok, "--") {
			continue
		}
		flagName := strings.TrimPrefix(tok, "--")
		if namePart, _, ok := strings.Cut(flagName, "="); ok {
			flagName = namePart
		}
		flagName = strings.TrimSpace(flagName)
		if len(flagName) < 5 {
			continue
		}
		out = append(out, flagName)
		if dotIdx := strings.LastIndexByte(flagName, '.'); dotIdx != -1 {
			leaf := flagName[dotIdx+1:]
			if len(leaf) >= 5 {
				out = append(out, leaf)
			}
		}
	}
	return out
}

func selectRelease(rels []ghRelease, rawTag string) *ghRelease {
	allowPre := isPrereleaseTag(rawTag)
	trimTarget := strings.TrimPrefix(strings.TrimPrefix(rawTag, "v"), "V")

	var eligible []ghRelease
	for _, r := range rels {
		if r.Draft {
			continue
		}
		if r.Prerelease {
			trimRel := strings.TrimPrefix(strings.TrimPrefix(r.TagName, "v"), "V")
			if !allowPre && trimRel != trimTarget {
				continue
			}
		}
		eligible = append(eligible, r)
	}
	if len(eligible) == 0 {
		return nil
	}

	normTarget := normalizeTag(rawTag)
	for i := range eligible {
		if normalizeTag(eligible[i].TagName) == normTarget {
			return &eligible[i]
		}
	}

	if isMajorOrMinorOnly(normTarget) {
		prefix := normTarget + "."
		for i := range eligible {
			if strings.HasPrefix(normalizeTag(eligible[i].TagName), prefix) {
				return &eligible[i]
			}
		}
	}

	if strings.EqualFold(strings.TrimSpace(rawTag), "latest") {
		return &eligible[0]
	}

	return nil
}

func isPrereleaseTag(tag string) bool {
	lower := strings.ToLower(tag)
	for _, marker := range []string{"-rc", "-alpha", "-beta", "-pre", "-preview", "-dev"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func normalizeTag(tag string) string {
	t := strings.TrimSpace(tag)
	t = strings.TrimPrefix(strings.TrimPrefix(t, "v"), "V")
	for {
		next := flavorSuffixRe.ReplaceAllString(t, "")
		if next == t {
			break
		}
		t = next
	}
	return strings.ToLower(t)
}

func isMajorOrMinorOnly(s string) bool {
	if s == "" {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

func containsIdentifier(body, ident string) bool {
	offset := 0
	for offset <= len(body)-len(ident) {
		idx := strings.Index(body[offset:], ident)
		if idx == -1 {
			return false
		}
		start := offset + idx
		end := start + len(ident)
		leftOK := start == 0 || !isIdentChar(body[start-1])
		rightOK := end == len(body) || !isIdentChar(body[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func containsPathToken(body, pathToken string) bool {
	offset := 0
	for offset <= len(body)-len(pathToken) {
		idx := strings.Index(body[offset:], pathToken)
		if idx == -1 {
			return false
		}
		start := offset + idx
		end := start + len(pathToken)
		leftOK := start == 0 || !isPathLeftChar(body[start-1])
		rightOK := end == len(body) || body[end] == '/' || !isPathRightChar(body[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}

func isIdentChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '_'
}

func isPathLeftChar(b byte) bool {
	return isIdentChar(b) || b == '.' || b == '/' || b == '-'
}

func isPathRightChar(b byte) bool {
	return isIdentChar(b) || b == '-'
}
