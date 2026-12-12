package kb

import (
	"embed"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
	"go.yaml.in/yaml/v4"
)

//go:embed rules/*.yaml
var rulesFS embed.FS

// MaxKBRules bounds the total number of KB rules loaded to prevent unbounded work.
const MaxKBRules = 1000

// Rule defines a curated application-level breaking-upgrade check loaded from YAML.
type Rule struct {
	ID           string   `yaml:"id"`
	Repositories []string `yaml:"repositories"`
	Trigger      string   `yaml:"trigger"` // "skipped_major" | "major_transition" | "minor_transition" | "variant_transition"
	FromMajor    int      `yaml:"from_major,omitempty"`
	ToMajor      int      `yaml:"to_major,omitempty"`
	FromMinor    int      `yaml:"from_minor,omitempty"`
	ToMinor      int      `yaml:"to_minor,omitempty"`
	AllowCalVer  bool     `yaml:"allow_calver,omitempty"`
	Variant      string   `yaml:"variant,omitempty"`
	Severity     string   `yaml:"severity"` // "CRITICAL" | "HIGH" | "MEDIUM" | "INFO"
	Summary      string   `yaml:"summary"`
	Impact       string   `yaml:"impact"`
	Fix          string   `yaml:"fix"`
}

// Engine evaluates embedded known-breaks rules against OCI image snapshots.
type Engine struct {
	rules []Rule
}

// LoadEmbedded reads and parses all embedded YAML rule files under rules/*.yaml.
func LoadEmbedded() (*Engine, error) {
	entries, err := rulesFS.ReadDir("rules")
	if err != nil {
		return nil, fmt.Errorf("read embedded kb rules dir: %w", err)
	}
	var all []Rule
	seenIDs := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yaml") && !strings.HasSuffix(entry.Name(), ".yml")) {
			continue
		}
		data, err := rulesFS.ReadFile("rules/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read embedded kb file %s: %w", entry.Name(), err)
		}
		var batch []Rule
		if err := yaml.Unmarshal(data, &batch); err != nil {
			return nil, fmt.Errorf("parse embedded kb file %s: %w", entry.Name(), err)
		}
		for i, r := range batch {
			if err := validateRule(r); err != nil {
				return nil, fmt.Errorf("invalid rule #%d in %s: %w", i, entry.Name(), err)
			}
			if seenIDs[r.ID] {
				return nil, fmt.Errorf("duplicate rule id %q in %s", r.ID, entry.Name())
			}
			seenIDs[r.ID] = true
		}
		all = append(all, batch...)
		if len(all) > MaxKBRules {
			return nil, fmt.Errorf("kb rule count %d exceeds maximum allowed %d", len(all), MaxKBRules)
		}
	}
	return &Engine{rules: all}, nil
}

func validateRule(r Rule) error {
	id := strings.TrimSpace(r.ID)
	if id == "" {
		return fmt.Errorf("empty rule id")
	}
	if !isValidKBID(id) {
		return fmt.Errorf("rule %q has invalid id charset (expected [A-Z0-9_])", r.ID)
	}
	if len(r.Repositories) == 0 {
		return fmt.Errorf("rule %s has no repositories", r.ID)
	}
	if strings.TrimSpace(r.Summary) == "" || strings.TrimSpace(r.Impact) == "" || strings.TrimSpace(r.Fix) == "" {
		return fmt.Errorf("rule %s must define non-empty summary, impact, and fix", r.ID)
	}
	switch r.Trigger {
	case "skipped_major", "major_transition", "minor_transition":
	case "variant_transition":
		if strings.TrimSpace(r.Variant) == "" {
			return fmt.Errorf("rule %s variant_transition requires variant", r.ID)
		}
	default:
		return fmt.Errorf("rule %s has unknown trigger %q", r.ID, r.Trigger)
	}
	if _, ok := parseSeverity(r.Severity); !ok {
		return fmt.Errorf("rule %s has unknown severity %q", r.ID, r.Severity)
	}
	return nil
}

func isValidKBID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// KnownRuleIDs returns the set of all embedded KB rule IDs.
func KnownRuleIDs() map[string]bool {
	eng, err := LoadEmbedded()
	if err != nil || eng == nil {
		return nil
	}
	out := make(map[string]bool, len(eng.rules))
	for _, r := range eng.rules {
		out[r.ID] = true
	}
	return out
}

// Rules returns a copy of the loaded KB rules.
func (e *Engine) Rules() []Rule {
	if e == nil || len(e.rules) == 0 {
		return nil
	}
	out := make([]Rule, len(e.rules))
	for i, r := range e.rules {
		if len(r.Repositories) > 0 {
			repos := make([]string, len(r.Repositories))
			copy(repos, r.Repositories)
			r.Repositories = repos
		}
		out[i] = r
	}
	return out
}

// Evaluate checks all KB rules for an oldSnap -> newSnap transition.
func (e *Engine) Evaluate(oldSnap, newSnap *diff.ImageSnapshot, spec *diff.ServiceSpec) []diff.Finding {
	if e == nil || oldSnap == nil || newSnap == nil || !newSnap.PlatformSupported {
		return nil
	}

	oldRepo := normalizeRepo(oldSnap)
	newRepo := normalizeRepo(newSnap)
	if oldRepo == "" || newRepo == "" {
		return nil
	}

	svc := ""
	if spec != nil {
		svc = spec.Name
	}

	var out []diff.Finding
	for _, r := range e.rules {
		if !matchesAnyRepo(r.Repositories, oldRepo) || !matchesAnyRepo(r.Repositories, newRepo) {
			continue
		}
		evDetail, ok := ruleMatches(r, oldSnap, newSnap)
		if !ok {
			continue
		}
		sev, _ := parseSeverity(r.Severity)
		out = append(out, diff.Finding{
			RuleID:   r.ID,
			Severity: sev,
			Service:  svc,
			OldRef:   oldSnap.Ref,
			NewRef:   newSnap.Ref,
			Summary:  r.Summary,
			Evidence: []string{fmt.Sprintf("Matched known upgrade rule %s (%s)", r.ID, evDetail)},
			Impact:   r.Impact,
			Fix:      r.Fix,
			DocsURL:  diff.DocsURLFor(r.ID),
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity
		}
		if out[i].RuleID != out[j].RuleID {
			return out[i].RuleID < out[j].RuleID
		}
		return out[i].Summary < out[j].Summary
	})
	return out
}

func normalizeRepo(snap *diff.ImageSnapshot) string {
	repo := strings.ToLower(strings.TrimSpace(snap.Repository))
	if repo == "" && snap.Ref != "" {
		ref := strings.TrimSpace(snap.Ref)
		if at := strings.IndexByte(ref, '@'); at != -1 {
			ref = ref[:at]
		}
		slash := strings.LastIndexByte(ref, '/')
		if colon := strings.LastIndexByte(ref, ':'); colon > slash {
			ref = ref[:colon]
		}
		repo = strings.ToLower(ref)
	}
	if first, rest, ok := strings.Cut(repo, "/"); ok {
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			repo = rest
		}
	}
	return repo
}

func matchesAnyRepo(candidates []string, repo string) bool {
	for _, cand := range candidates {
		c := strings.ToLower(strings.TrimSpace(cand))
		if first, rest, ok := strings.Cut(c, "/"); ok {
			if strings.ContainsAny(first, ".:") || first == "localhost" {
				c = rest
			}
		}
		if strings.EqualFold(c, repo) {
			return true
		}
		// Match registry-mirrored paths such as mirror/library/mariadb or proxy/immich-app/immich-server.
		if strings.Contains(c, "/") && strings.HasSuffix(repo, "/"+c) {
			return true
		}
	}
	return false
}

func ruleMatches(r Rule, oldSnap, newSnap *diff.ImageSnapshot) (string, bool) {
	switch r.Trigger {
	case "variant_transition":
		oldState, oldLabel := detectVariantState(oldSnap, r.Variant)
		newState, newLabel := detectVariantState(newSnap, r.Variant)
		if oldState == 0 || newState == 0 || oldState == newState {
			return "", false
		}
		return fmt.Sprintf("%s -> %s", oldLabel, newLabel), true

	case "skipped_major":
		if r.AllowCalVer {
			return "", false
		}
		oldMaj, _, oldVer, okO := resolveSnapshotVersion(oldSnap, false)
		newMaj, _, newVer, okN := resolveSnapshotVersion(newSnap, false)
		if !okO || !okN {
			return "", false
		}
		if newMaj-oldMaj > 1 {
			return fmt.Sprintf("%s -> %s", oldVer, newVer), true
		}
		if newMaj < oldMaj {
			return fmt.Sprintf("downgrade %s -> %s", oldVer, newVer), true
		}
		return "", false

	case "major_transition":
		oldMaj, _, oldVer, okO := resolveSnapshotVersion(oldSnap, r.AllowCalVer)
		newMaj, _, newVer, okN := resolveSnapshotVersion(newSnap, r.AllowCalVer)
		if !okO || !okN {
			return "", false
		}
		if oldMaj <= r.FromMajor && newMaj >= r.ToMajor {
			return fmt.Sprintf("%s -> %s", oldVer, newVer), true
		}
		return "", false

	case "minor_transition":
		oldMaj, oldMin, oldVer, okO := resolveSnapshotVersion(oldSnap, r.AllowCalVer)
		newMaj, newMin, newVer, okN := resolveSnapshotVersion(newSnap, r.AllowCalVer)
		if !okO || !okN {
			return "", false
		}
		oldMatches := oldMaj < r.FromMajor || (oldMaj == r.FromMajor && oldMin <= r.FromMinor)
		newMatches := newMaj > r.ToMajor || (newMaj == r.ToMajor && newMin >= r.ToMinor)
		if oldMatches && newMatches {
			return fmt.Sprintf("%s -> %s", oldVer, newVer), true
		}
		return "", false

	default:
		return "", false
	}
}

// detectVariantState returns +1 if the snapshot has the variant, -1 if it clearly does not,
// and 0 if unknown (e.g. digest-only snapshot with no tag and no config signal).
func detectVariantState(snap *diff.ImageSnapshot, variant string) (int, string) {
	if snap == nil {
		return 0, ""
	}
	tag := strings.TrimSpace(snap.Tag)
	if tag != "" {
		if hasVariantSegment(tag, variant) {
			return 1, tag
		}
		return -1, tag
	}
	// Fallback for digest-only snapshots (e.g. gitea/gitea@sha256:...) using image config.
	if strings.EqualFold(strings.TrimSpace(variant), "rootless") {
		if snap.Volumes["/var/lib/gitea"] || strings.EqualFold(snap.Env["GITEA_WORK_DIR"], "/var/lib/gitea") {
			return 1, "digest(rootless)"
		}
		if snap.Volumes["/data"] || strings.EqualFold(snap.WorkingDir, "/data") {
			return -1, "digest(standard)"
		}
	}
	return 0, ""
}

var versionEnvKeys = []string{
	"MARIADB_VERSION",
	"MYSQL_VERSION",
	"PG_VERSION",
	"PG_MAJOR",
	"NEXTCLOUD_VERSION",
	"GITEA_VERSION",
	"GRAFANA_VERSION",
	"PAPERLESS_VERSION",
	"KEYCLOAK_VERSION",
	"AUTHENTIK_VERSION",
	"AUTHELIA_VERSION",
	"VERSION",
	"APP_VERSION",
}

// resolveSnapshotVersion extracts (major, minor, displayLabel, ok) from snap.Tag first,
// falling back to OCI version labels and well-known image config ENV version variables
// so floating tags like :lts or :latest still trigger KB rules.
func resolveSnapshotVersion(snap *diff.ImageSnapshot, allowCalVer bool) (int, int, string, bool) {
	if snap == nil {
		return 0, 0, "", false
	}
	if tag := strings.TrimSpace(snap.Tag); tag != "" {
		if maj, min, ok := parseMajorMinor(tag, allowCalVer); ok {
			return maj, min, tag, true
		}
	}
	if snap.Labels != nil {
		if v := strings.TrimSpace(snap.Labels["org.opencontainers.image.version"]); v != "" {
			if maj, min, ok := parseMajorMinor(v, allowCalVer); ok {
				return maj, min, formatResolvedLabel(snap.Tag, v), true
			}
		}
	}
	if snap.Env != nil {
		for _, k := range versionEnvKeys {
			if v := strings.TrimSpace(snap.Env[k]); v != "" {
				if maj, min, ok := parseMajorMinor(v, allowCalVer); ok {
					return maj, min, formatResolvedLabel(snap.Tag, v), true
				}
			}
		}
	}
	return 0, 0, "", false
}

func formatResolvedLabel(tag, resolved string) string {
	t := strings.TrimSpace(tag)
	if t == "" {
		return resolved
	}
	return fmt.Sprintf("%s [%s]", t, resolved)
}

func hasVariantSegment(tag, variant string) bool {
	t := strings.ToLower(strings.TrimSpace(tag))
	v := strings.ToLower(strings.TrimSpace(variant))
	if t == "" || v == "" {
		return false
	}
	return t == v ||
		strings.HasPrefix(t, v+"-") ||
		strings.HasSuffix(t, "-"+v) ||
		strings.Contains(t, "-"+v+"-")
}

func parseMajorMinor(tag string, allowCalVer bool) (int, int, bool) {
	t := strings.TrimSpace(tag)
	if t == "" {
		return 0, 0, false
	}
	// Strip Debian package epoch prefix such as "1:11.4.2+maria~ubu2404".
	if colon := strings.IndexByte(t, ':'); colon > 0 && colon <= 3 {
		if _, err := strconv.Atoi(t[:colon]); err == nil {
			t = t[colon+1:]
		}
	}
	t = strings.TrimPrefix(strings.TrimPrefix(t, "v"), "V")
	if dash := strings.IndexByte(t, '-'); dash != -1 {
		t = t[:dash]
	}
	if plus := strings.IndexByte(t, '+'); plus != -1 {
		t = t[:plus]
	}
	if tilde := strings.IndexByte(t, '~'); tilde != -1 {
		t = t[:tilde]
	}
	if t == "" {
		return 0, 0, false
	}
	parts := strings.Split(t, ".")
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return 0, 0, false
	}
	if !allowCalVer && maj >= 1990 {
		return 0, 0, false
	}
	min := 0
	if len(parts) >= 2 {
		m, err := strconv.Atoi(parts[1])
		if err != nil || m < 0 {
			return 0, 0, false
		}
		min = m
	}
	return maj, min, true
}

func parseSeverity(raw string) (diff.Severity, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "CRITICAL":
		return diff.SeverityCritical, true
	case "HIGH":
		return diff.SeverityHigh, true
	case "MEDIUM":
		return diff.SeverityMedium, true
	case "INFO":
		return diff.SeverityInfo, true
	default:
		return diff.SeverityInfo, false
	}
}
