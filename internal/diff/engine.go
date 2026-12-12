package diff

import (
	"fmt"
	"sort"
)

// Amplification bounds per service evaluation to keep output and runtime bounded
// even on hostile images with tens of thousands of ENV vars.
const (
	MaxFindingsPerRule    = 50
	MaxEvidencePerFinding = 25
)

// Evaluate runs the deterministic rule engine on oldSnap -> newSnap against optional spec (nil in standalone `dockflight diff`).
func Evaluate(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding {
	// Rule 1 always runs first even if digests match (e.g. checking single-platform image on unsupported arch).
	var findings []Finding
	if !newSnap.PlatformSupported {
		findings = append(findings, evalPlatformDropped(oldSnap, newSnap, spec))
		return findings
	}

	// Fast-path: identical immutable digest on supported platform skips contract diff,
	// while still surfacing UNPINNED_TAG (INFO) if either reference is unpinned.
	sameDigest := (oldSnap.IndexDigest != "" && oldSnap.IndexDigest == newSnap.IndexDigest) ||
		(oldSnap.ManifestDigest != "" && oldSnap.ManifestDigest == newSnap.ManifestDigest)
	if sameDigest {
		if isUnpinned(oldSnap) || isUnpinned(newSnap) {
			svc := ""
			if spec != nil {
				svc = spec.Name
			}
			return []Finding{makeFinding("UNPINNED_TAG", SeverityInfo, svc, oldSnap, newSnap,
				"Unpinned image tag",
				[]string{"Current or target reference uses `:latest` or omits an explicit tag/digest"},
				"", "Unpinned tag; results reflect remote registry state at time of run.",
				"Pin explicit version tags (or run `dockflight lock`) for reproducible checks.")}
		}
		return nil
	}

	if spec == nil {
		findings = evaluateStandalone(oldSnap, newSnap)
	} else {
		findings = evaluateComposeRules(oldSnap, newSnap, spec)
	}
	if f, ok := evalBaseOSShift(oldSnap, newSnap, spec); ok {
		findings = append(findings, f)
	}

	// Sort deterministically: highest severity first, then RuleID, then Summary.
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return findings[i].Severity > findings[j].Severity
		}
		if findings[i].RuleID != findings[j].RuleID {
			return findings[i].RuleID < findings[j].RuleID
		}
		return findings[i].Summary < findings[j].Summary
	})
	return capFindings(findings, oldSnap, newSnap, spec)
}

func capFindings(findings []Finding, oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding {
	if len(findings) == 0 {
		return findings
	}
	for i := range findings {
		if len(findings[i].Evidence) > MaxEvidencePerFinding {
			omitted := len(findings[i].Evidence) - MaxEvidencePerFinding
			ev := make([]string, MaxEvidencePerFinding+1)
			copy(ev, findings[i].Evidence[:MaxEvidencePerFinding])
			ev[MaxEvidencePerFinding] = fmt.Sprintf("... and %d more evidence item(s) omitted", omitted)
			findings[i].Evidence = ev
		}
	}
	counts := make(map[string]int)
	omittedByRule := make(map[string]int)
	omittedMaxSev := make(map[string]Severity)
	var out []Finding
	for _, f := range findings {
		if counts[f.RuleID] < MaxFindingsPerRule {
			counts[f.RuleID]++
			out = append(out, f)
		} else {
			omittedByRule[f.RuleID]++
			if omittedByRule[f.RuleID] == 1 || f.Severity > omittedMaxSev[f.RuleID] {
				omittedMaxSev[f.RuleID] = f.Severity
			}
		}
	}
	if len(omittedByRule) > 0 {
		svc := ""
		if spec != nil {
			svc = spec.Name
		}
		var ruleIDs []string
		for id := range omittedByRule {
			ruleIDs = append(ruleIDs, id)
		}
		sort.Strings(ruleIDs)
		for _, id := range ruleIDs {
			n := omittedByRule[id]
			out = append(out, makeFinding(
				id,
				omittedMaxSev[id],
				svc,
				oldSnap,
				newSnap,
				fmt.Sprintf("%d additional %s finding(s) omitted (cap %d per rule)", n, id, MaxFindingsPerRule),
				[]string{fmt.Sprintf("Truncated %d additional %s finding(s) to prevent output amplification", n, id)},
				"",
				"Additional findings of this rule were omitted after reaching the per-rule cap.",
				"Inspect the image diff directly if you need the full list.",
			))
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
	}
	return out
}

func makeFinding(ruleID string, sev Severity, svc string, oldSnap, newSnap *ImageSnapshot, summary string, evidence []string, collide, impact, fix string) Finding {
	return Finding{
		RuleID:         ruleID,
		Severity:       sev,
		Service:        svc,
		OldRef:         oldSnap.Ref,
		NewRef:         newSnap.Ref,
		Summary:        summary,
		Evidence:       evidence,
		ComposeCollide: collide,
		Impact:         impact,
		Fix:            fix,
		DocsURL:        DocsURLFor(ruleID),
	}
}
