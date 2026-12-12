package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/kb"
)

// DefaultIgnoreFileName is the configuration filename searched for rule suppressions.
const DefaultIgnoreFileName = ".dockflight.yml"

// Safety bounds for parsing untrusted .dockflight.yml files.
const (
	MaxIgnoreFileBytes = 256 * 1024 // 256 KiB
	MaxIgnoreRules     = 500
	MaxYAMLNodes       = 5000
	MaxYAMLAliases     = 32
	MaxYAMLDepth       = 16
)

// IgnoreRule specifies a suppression entry matching a rule ID (and optionally a service).
type IgnoreRule struct {
	Service string `yaml:"service,omitempty"`
	Rule    string `yaml:"rule,omitempty"`
	Reason  string `yaml:"reason,omitempty"`
	Expires string `yaml:"expires,omitempty"`
}

// IgnoreFile represents the parsed contents of a .dockflight.yml file.
type IgnoreFile struct {
	Ignore []IgnoreRule `yaml:"ignore"`
}

// ApplyOptions controls suppression behavior when applying .dockflight.yml.
type ApplyOptions struct {
	// AllowCritical permits suppressing CRITICAL findings. Defaults to false
	// so CI gates cannot silently ignore data-loss / dropped-platform findings.
	AllowCritical bool
	// Now overrides the current time for evaluating expires: dates (defaults to time.Now().UTC()).
	Now time.Time
	// Ctx optionally cancels long suppression passes.
	Ctx context.Context
}

var (
	knownRulesOnce sync.Once
	knownRulesSet  map[string]bool
)

func allKnownRuleIDs() map[string]bool {
	knownRulesOnce.Do(func() {
		knownRulesSet = diff.KnownCoreRuleIDs()
		for id := range kb.KnownRuleIDs() {
			knownRulesSet[strings.ToUpper(id)] = true
		}
	})
	return knownRulesSet
}

// LoadIgnoreFile reads and validates a .dockflight.yml file.
// Returns (IgnoreFile{}, false, nil) if path does not exist.
// Returns an error if YAML is invalid, oversized, contains unknown fields,
// uses excessive aliases, omits rule, or references an unknown rule ID.
func LoadIgnoreFile(path string) (IgnoreFile, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return IgnoreFile{}, false, nil
		}
		return IgnoreFile{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return IgnoreFile{}, false, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		return IgnoreFile{}, false, fmt.Errorf("read %s: path is a directory", path)
	}
	if info.Size() > MaxIgnoreFileBytes {
		return IgnoreFile{}, false, fmt.Errorf("read %s: file size %d exceeds maximum allowed %d bytes", path, info.Size(), MaxIgnoreFileBytes)
	}

	limited := io.LimitReader(f, MaxIgnoreFileBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return IgnoreFile{}, false, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > MaxIgnoreFileBytes {
		return IgnoreFile{}, false, fmt.Errorf("read %s: file exceeds maximum allowed %d bytes", path, MaxIgnoreFileBytes)
	}

	cfg, err := ParseIgnoreBytes(path, data)
	if err != nil {
		return IgnoreFile{}, false, err
	}
	return cfg, true, nil
}

// ParseIgnoreBytes parses and validates .dockflight.yml bytes with strict schema
// and resource limits.
func ParseIgnoreBytes(sourceName string, data []byte) (IgnoreFile, error) {
	if len(data) > MaxIgnoreFileBytes {
		return IgnoreFile{}, fmt.Errorf("parse %s: size %d exceeds maximum allowed %d bytes", sourceName, len(data), MaxIgnoreFileBytes)
	}

	// Strip optional UTF-8 BOM.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	// First pass: parse into yaml.Node WITHOUT alias expansion to defeat YAML bombs.
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return IgnoreFile{}, fmt.Errorf("parse %s: %w", sourceName, err)
	}
	if err := checkYAMLComplexity(&doc); err != nil {
		return IgnoreFile{}, fmt.Errorf("parse %s: %w", sourceName, err)
	}

	// Second pass: decode with KnownFields(true) so typos like "rul:" fail closed.
	var cfg IgnoreFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return IgnoreFile{}, fmt.Errorf("parse %s: %w", sourceName, err)
	}

	if len(cfg.Ignore) > MaxIgnoreRules {
		return IgnoreFile{}, fmt.Errorf("parse %s: %d ignore entries exceed maximum allowed %d", sourceName, len(cfg.Ignore), MaxIgnoreRules)
	}

	known := allKnownRuleIDs()
	for i, r := range cfg.Ignore {
		svc := strings.TrimSpace(r.Service)
		rule := strings.ToUpper(strings.TrimSpace(r.Rule))
		reason := strings.TrimSpace(r.Reason)
		expires := strings.TrimSpace(r.Expires)

		if rule == "" {
			if svc == "" {
				return IgnoreFile{}, fmt.Errorf("parse %s: ignore[%d] must specify rule", sourceName, i)
			}
			return IgnoreFile{}, fmt.Errorf("parse %s: ignore[%d] for service %q must specify rule (service-only wildcards are not allowed)", sourceName, i, svc)
		}
		if !isValidRuleIDCharset(rule) {
			return IgnoreFile{}, fmt.Errorf("parse %s: ignore[%d] has invalid rule ID %q", sourceName, i, r.Rule)
		}
		if !known[rule] {
			return IgnoreFile{}, fmt.Errorf("parse %s: ignore[%d] references unknown rule ID %q", sourceName, i, rule)
		}
		if expires != "" {
			if _, err := time.Parse("2006-01-02", expires); err != nil {
				return IgnoreFile{}, fmt.Errorf("parse %s: ignore[%d] has invalid expires date %q (expected YYYY-MM-DD)", sourceName, i, expires)
			}
		}

		cfg.Ignore[i].Service = svc
		cfg.Ignore[i].Rule = rule
		cfg.Ignore[i].Reason = reason
		cfg.Ignore[i].Expires = expires
	}

	return cfg, nil
}

func checkYAMLComplexity(root *yaml.Node) error {
	if root == nil {
		return nil
	}
	nodes := 0
	aliases := 0
	var walk func(n *yaml.Node, depth int) error
	walk = func(n *yaml.Node, depth int) error {
		if depth > MaxYAMLDepth {
			return fmt.Errorf("YAML nesting depth exceeds maximum allowed (%d)", MaxYAMLDepth)
		}
		nodes++
		if nodes > MaxYAMLNodes {
			return fmt.Errorf("YAML node count exceeds maximum allowed (%d)", MaxYAMLNodes)
		}
		if n.Kind == yaml.AliasNode {
			aliases++
			if aliases > MaxYAMLAliases {
				return fmt.Errorf("YAML alias count exceeds maximum allowed (%d)", MaxYAMLAliases)
			}
			return nil
		}
		for _, child := range n.Content {
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, 0)
}

func isValidRuleIDCharset(id string) bool {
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

// DiscoverAndLoad searches dirs in order for .dockflight.yml, returning the first
// found IgnoreFile and its path, or (IgnoreFile{}, "", nil) if none exist.
func DiscoverAndLoad(dirs ...string) (IgnoreFile, string, error) {
	return DiscoverAndLoadContext(context.Background(), dirs...)
}

// DiscoverAndLoadContext searches dirs in order for .dockflight.yml, respecting ctx cancellation.
func DiscoverAndLoadContext(ctx context.Context, dirs ...string) (IgnoreFile, string, error) {
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return IgnoreFile{}, "", err
			}
		}
		if strings.TrimSpace(dir) == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if seen[cleanDir] {
			continue
		}
		seen[cleanDir] = true

		candidate := filepath.Join(cleanDir, DefaultIgnoreFileName)
		cfg, found, err := LoadIgnoreFile(candidate)
		if err != nil {
			return IgnoreFile{}, "", err
		}
		if found {
			return cfg, candidate, nil
		}
	}
	return IgnoreFile{}, "", nil
}

// ApplySuppressions filters matching non-CRITICAL findings out of reports and returns
// the updated slice plus the count of suppressed findings.
func (f IgnoreFile) ApplySuppressions(reports []diff.ServiceReport) ([]diff.ServiceReport, int) {
	out, suppressed, _ := f.ApplySuppressionsWithOptions(reports, ApplyOptions{})
	return out, len(suppressed)
}

// ApplySuppressionsWithOptions filters matching findings according to opts, returning
// the updated reports, structured audit entries for suppressed findings, and any
// human-readable warnings (such as blocked CRITICAL suppressions or expired entries).
func (f IgnoreFile) ApplySuppressionsWithOptions(reports []diff.ServiceReport, opts ApplyOptions) ([]diff.ServiceReport, []diff.SuppressedFinding, []string) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	var activeRules []IgnoreRule
	var warnings []string
	for _, r := range f.Ignore {
		if exp := strings.TrimSpace(r.Expires); exp != "" {
			if expDate, err := time.Parse("2006-01-02", exp); err == nil && expDate.Before(today) {
				target := r.Rule
				if r.Service != "" {
					target = r.Service + ":" + r.Rule
				}
				warnings = append(warnings, fmt.Sprintf("ignore rule for %s expired on %s and was not applied", target, exp))
				continue
			}
		}
		activeRules = append(activeRules, r)
	}

	out := make([]diff.ServiceReport, len(reports))
	var suppressed []diff.SuppressedFinding

	for i, rep := range reports {
		if opts.Ctx != nil && opts.Ctx.Err() != nil {
			// Copy remaining reports untouched on cancellation.
			for j := i; j < len(reports); j++ {
				repCopy := reports[j]
				if repCopy.Findings == nil {
					repCopy.Findings = []diff.Finding{}
				} else {
					cp := make([]diff.Finding, len(repCopy.Findings))
					copy(cp, repCopy.Findings)
					repCopy.Findings = cp
				}
				out[j] = repCopy
			}
			break
		}

		kept := make([]diff.Finding, 0, len(rep.Findings))
		for _, finding := range rep.Findings {
			matchedRule, matched := matchAnyRule(activeRules, rep.Service, finding)
			if matched {
				svcName := strings.TrimSpace(finding.Service)
				if svcName == "" {
					svcName = strings.TrimSpace(rep.Service)
				}
				if finding.Severity == diff.SeverityCritical && !opts.AllowCritical {
					warnings = append(warnings, fmt.Sprintf(
						"cannot suppress CRITICAL finding %s on %s via .dockflight.yml (pass --allow-ignore-critical to override)",
						finding.RuleID, svcName,
					))
					kept = append(kept, finding)
					continue
				}
				suppressed = append(suppressed, diff.SuppressedFinding{
					RuleID:   finding.RuleID,
					Severity: finding.Severity,
					Service:  svcName,
					Reason:   matchedRule.Reason,
				})
				continue
			}
			kept = append(kept, finding)
		}
		repCopy := rep
		repCopy.Findings = kept
		out[i] = repCopy
	}

	return out, suppressed, warnings
}

func matchAnyRule(rules []IgnoreRule, reportService string, finding diff.Finding) (IgnoreRule, bool) {
	for _, rule := range rules {
		if matchIgnoreRule(rule, reportService, finding) {
			return rule, true
		}
	}
	return IgnoreRule{}, false
}

func matchIgnoreRule(rule IgnoreRule, reportService string, finding diff.Finding) bool {
	rulePattern := strings.TrimSpace(rule.Rule)
	svcPattern := strings.TrimSpace(rule.Service)
	// Never match empty rulePattern (prevents service-only wildcard suppression even on unvalidated structs).
	if rulePattern == "" {
		return false
	}

	if !strings.EqualFold(rulePattern, strings.TrimSpace(finding.RuleID)) {
		return false
	}

	if svcPattern == "" {
		return true
	}

	findingSvc := strings.TrimSpace(finding.Service)
	if findingSvc == "" {
		findingSvc = strings.TrimSpace(reportService)
	}
	if findingSvc == "" {
		return false
	}

	if findingSvc == svcPattern {
		return true
	}

	if !strings.Contains(svcPattern, "/") {
		if idx := strings.LastIndex(findingSvc, "/"); idx != -1 {
			if findingSvc[idx+1:] == svcPattern {
				return true
			}
		}
	}

	return false
}
