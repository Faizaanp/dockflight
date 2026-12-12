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
