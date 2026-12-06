package diff

const MandatoryFooter = "Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal).\nNot checked: application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes."

// ComputeExitCode maps findings deterministically to 0, 1, or 2.
// Runtime/network/YAML/git errors are handled at the CLI boundary with exit code 3.
func ComputeExitCode(reports []ServiceReport, strict bool) int {
	highest := SeverityInfo
	hasAny := false
	for _, r := range reports {
		for _, f := range r.Findings {
			hasAny = true
			if f.Severity > highest {
				highest = f.Severity
			}
		}
	}
	if !hasAny {
		return 0
	}
	switch highest {
	case SeverityCritical:
		return 2
	case SeverityHigh:
		return 1
	case SeverityMedium:
		if strict {
			return 1
		}
		return 0
	default:
		return 0
	}
}
