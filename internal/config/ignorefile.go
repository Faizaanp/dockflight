package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/faizaanp/dockflight/internal/diff"
)

// DefaultIgnoreFileName is the configuration filename searched for rule suppressions.
const DefaultIgnoreFileName = ".dockflight.yml"

// IgnoreRule specifies a suppression entry matching a service, a rule ID, or both.
type IgnoreRule struct {
	Service string `yaml:"service,omitempty"`
	Rule    string `yaml:"rule,omitempty"`
}

// IgnoreFile represents the parsed contents of a .dockflight.yml file.
type IgnoreFile struct {
	Ignore []IgnoreRule `yaml:"ignore"`
}

// LoadIgnoreFile reads and validates a .dockflight.yml file.
// Returns (IgnoreFile{}, false, nil) if path does not exist.
// Returns an error if YAML is invalid or any ignore rule has both service and rule empty.
func LoadIgnoreFile(path string) (IgnoreFile, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return IgnoreFile{}, false, nil
		}
		return IgnoreFile{}, false, fmt.Errorf("read %s: %w", path, err)
	}

	var cfg IgnoreFile
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return IgnoreFile{}, false, fmt.Errorf("parse %s: %w", path, err)
	}

	for i, r := range cfg.Ignore {
		svc := strings.TrimSpace(r.Service)
		rule := strings.TrimSpace(r.Rule)
		if svc == "" && rule == "" {
			return IgnoreFile{}, false, fmt.Errorf("parse %s: ignore[%d] must specify service or rule", path, i)
		}
		cfg.Ignore[i].Service = svc
		cfg.Ignore[i].Rule = rule
	}

	return cfg, true, nil
}

// DiscoverAndLoad searches dirs in order for .dockflight.yml, returning the first
// found IgnoreFile and its path, or (IgnoreFile{}, "", nil) if none exist.
func DiscoverAndLoad(dirs ...string) (IgnoreFile, string, error) {
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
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

// ApplySuppressions filters matching findings out of reports and returns the
// updated slice plus the count of suppressed findings.
func (f IgnoreFile) ApplySuppressions(reports []diff.ServiceReport) ([]diff.ServiceReport, int) {
	out := make([]diff.ServiceReport, len(reports))
	suppressed := 0

	for i, rep := range reports {
		kept := make([]diff.Finding, 0, len(rep.Findings))
		for _, finding := range rep.Findings {
			if f.matchesAny(rep.Service, finding) {
				suppressed++
				continue
			}
			kept = append(kept, finding)
		}
		repCopy := rep
		repCopy.Findings = kept
		out[i] = repCopy
	}

	return out, suppressed
}

func (f IgnoreFile) matchesAny(reportService string, finding diff.Finding) bool {
	for _, rule := range f.Ignore {
		if matchIgnoreRule(rule, reportService, finding) {
			return true
		}
	}
	return false
}

func matchIgnoreRule(rule IgnoreRule, reportService string, finding diff.Finding) bool {
	rulePattern := strings.TrimSpace(rule.Rule)
	svcPattern := strings.TrimSpace(rule.Service)
	if rulePattern == "" && svcPattern == "" {
		return false
	}

	if rulePattern != "" && !strings.EqualFold(rulePattern, strings.TrimSpace(finding.RuleID)) {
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
