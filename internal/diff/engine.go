package diff

import "sort"

// Evaluate runs the deterministic rule engine on oldSnap -> newSnap against optional spec (nil in standalone `dockflight diff`).
func Evaluate(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding {
	// Rule 1 always runs first even if digests match (e.g. checking single-platform image on unsupported arch).
	var findings []Finding
	if !newSnap.PlatformSupported {
		findings = append(findings, evalPlatformDropped(oldSnap, newSnap, spec))
		return findings
	}

	// Fast-path: identical immutable digest on supported platform returns zero findings immediately.
	if oldSnap.IndexDigest != "" && oldSnap.IndexDigest == newSnap.IndexDigest {
		return nil
	}
	if oldSnap.ManifestDigest != "" && oldSnap.ManifestDigest == newSnap.ManifestDigest {
		return nil
	}

	if spec == nil {
		findings = evaluateStandalone(oldSnap, newSnap)
	} else {
		findings = evaluateComposeRules(oldSnap, newSnap, spec)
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
	return findings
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
