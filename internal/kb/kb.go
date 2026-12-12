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
		}
		all = append(all, batch...)
	}
	return &Engine{rules: all}, nil
}

func validateRule(r Rule) error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("empty rule id")
	}
	if len(r.Repositories) == 0 {
		return fmt.Errorf("rule %s has no repositories", r.ID)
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
	if oldRepo == "" || newRepo == "" || !strings.EqualFold(oldRepo, newRepo) {
		return nil
	}

	svc := ""
	if spec != nil {
		svc = spec.Name
	}

	var out []diff.Finding
	for _, r := range e.rules {
		if !matchesAnyRepo(r.Repositories, newRepo) {
			continue
		}
		if !ruleMatches(r, oldSnap, newSnap) {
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
			Evidence: []string{fmt.Sprintf("Matched known upgrade rule %s (%s -> %s)", r.ID, oldSnap.Tag, newSnap.Tag)},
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
	}
	return false
}

func ruleMatches(r Rule, oldSnap, newSnap *diff.ImageSnapshot) bool {
	switch r.Trigger {
	case "variant_transition":
		if strings.TrimSpace(oldSnap.Tag) == "" || strings.TrimSpace(newSnap.Tag) == "" {
			return false
		}
		oldHas := hasVariantSegment(oldSnap.Tag, r.Variant)
		newHas := hasVariantSegment(newSnap.Tag, r.Variant)
		return oldHas != newHas

	case "skipped_major":
		if r.AllowCalVer {
			return false
		}
		oldMaj, _, okO := parseMajorMinor(oldSnap.Tag, false)
		newMaj, _, okN := parseMajorMinor(newSnap.Tag, false)
		return okO && okN && newMaj-oldMaj > 1

	case "major_transition":
		oldMaj, _, okO := parseMajorMinor(oldSnap.Tag, r.AllowCalVer)
		newMaj, _, okN := parseMajorMinor(newSnap.Tag, r.AllowCalVer)
		return okO && okN && oldMaj <= r.FromMajor && newMaj >= r.ToMajor

	case "minor_transition":
		oldMaj, oldMin, okO := parseMajorMinor(oldSnap.Tag, r.AllowCalVer)
		newMaj, newMin, okN := parseMajorMinor(newSnap.Tag, r.AllowCalVer)
		if !okO || !okN {
			return false
		}
		oldMatches := oldMaj < r.FromMajor || (oldMaj == r.FromMajor && oldMin <= r.FromMinor)
		newMatches := newMaj > r.ToMajor || (newMaj == r.ToMajor && newMin >= r.ToMinor)
		return oldMatches && newMatches

	default:
		return false
	}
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
	t = strings.TrimPrefix(strings.TrimPrefix(t, "v"), "V")
	if dash := strings.IndexByte(t, '-'); dash != -1 {
		t = t[:dash]
	}
	if plus := strings.IndexByte(t, '+'); plus != -1 {
		t = t[:plus]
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
