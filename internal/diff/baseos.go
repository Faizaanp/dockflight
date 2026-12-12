package diff

import (
	"fmt"
	"strings"
)

const (
	baseOSDistroless  = "distroless"
	baseOSAlpineMusl  = "alpine/musl"
	baseOSDebianGlibc = "debian/glibc"
)

var (
	debianBaseLabelTokens = []string{
		"debian", "ubuntu", "bookworm", "trixie", "bullseye", "buster", "jammy", "noble", "focal",
	}
	debianTagTokens = []string{
		"slim", "bookworm", "trixie", "bullseye", "buster", "debian", "ubuntu", "jammy", "noble", "focal",
	}
)

// hasOSWordToken checks whether raw contains tok as a delimited word token
// (optionally followed by version digits like "debian12" or "alpine3").
// Prevents substring false positives such as "notalpine" matching "alpine".
func hasOSWordToken(raw, tok string) bool {
	if raw == "" || tok == "" {
		return false
	}
	fields := strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	for _, f := range fields {
		if f == tok {
			return true
		}
		if strings.HasPrefix(f, tok) && len(f) > len(tok) {
			next := f[len(tok)]
			if next >= '0' && next <= '9' {
				return true
			}
		}
	}
	return false
}

func classifyBaseOS(snap *ImageSnapshot) string {
	family, _ := classifyBaseOSWithSource(snap)
	return family
}

func classifyBaseOSWithSource(snap *ImageSnapshot) (string, string) {
	if snap == nil {
		return "", ""
	}
	rawBase := strings.TrimSpace(snap.Labels["org.opencontainers.image.base.name"])
	rawTag := strings.TrimSpace(snap.Tag)
	repo := normalizeRepoIdentity(snap)

	// 1. Check distroless first (so gcr.io/distroless/static-debian12 classifies as distroless, not debian/glibc).
	if hasOSWordToken(rawBase, "distroless") {
		return baseOSDistroless, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
	}
	if hasOSWordToken(rawTag, "distroless") {
		return baseOSDistroless, fmt.Sprintf("tag %q", rawTag)
	}
	if hasOSWordToken(repo, "distroless") {
		return baseOSDistroless, fmt.Sprintf("repository %q", repo)
	}

	// 2. Check alpine/musl second.
	if hasOSWordToken(rawBase, "alpine") {
		return baseOSAlpineMusl, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
	}
	if hasOSWordToken(rawTag, "alpine") {
		return baseOSAlpineMusl, fmt.Sprintf("tag %q", rawTag)
	}
	if repo == "library/alpine" || repo == "alpine" {
		return baseOSAlpineMusl, fmt.Sprintf("repository %q", repo)
	}

	// 3. Check debian/glibc third.
	for _, tok := range debianBaseLabelTokens {
		if hasOSWordToken(rawBase, tok) {
			return baseOSDebianGlibc, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
		}
	}
	for _, tok := range debianTagTokens {
		if hasOSWordToken(rawTag, tok) {
			return baseOSDebianGlibc, fmt.Sprintf("tag %q", rawTag)
		}
	}
	if repo == "library/debian" || repo == "debian" || repo == "library/ubuntu" || repo == "ubuntu" {
		return baseOSDebianGlibc, fmt.Sprintf("repository %q", repo)
	}

	return "", ""
}

func usesCmdShellHealthcheck(snap *ImageSnapshot) bool {
	return snap != nil &&
		snap.Healthcheck != nil &&
		!snap.Healthcheck.Disabled &&
		len(snap.Healthcheck.Test) > 0 &&
		snap.Healthcheck.Test[0] == "CMD-SHELL"
}

func evalBaseOSShift(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) (Finding, bool) {
	if oldSnap == nil || newSnap == nil {
		return Finding{}, false
	}
	oldOS, oldSrc := classifyBaseOSWithSource(oldSnap)
	newOS, newSrc := classifyBaseOSWithSource(newSnap)
	if oldOS == "" || newOS == "" || oldOS == newOS {
		return Finding{}, false
	}

	svc := ""
	hasCmd := false
	hasComposeShellHC := false
	if spec != nil {
		svc = spec.Name
		hasCmd = spec.HasExplicitCommand
		hasComposeShellHC = spec.HasComposeShellHealthcheck
	}
	hasImageShellHC := usesCmdShellHealthcheck(newSnap)

	sev := SeverityInfo
	if hasCmd || hasImageShellHC || hasComposeShellHC {
		sev = SeverityMedium
	}

	var collideParts []string
	if hasCmd {
		collideParts = append(collideParts, "Compose sets explicit `command:`")
	}
	if hasComposeShellHC {
		collideParts = append(collideParts, "Compose uses `CMD-SHELL` `healthcheck:`")
	}
	if hasImageShellHC {
		collideParts = append(collideParts, "new image uses `CMD-SHELL` HEALTHCHECK")
	}
	collide := strings.Join(collideParts, " and ")

	var impact, fix string
	switch newOS {
	case baseOSDistroless:
		impact = "Distroless images omit `/bin/sh` and standard shell utilities; shell-based `command:` wrappers, `CMD-SHELL` healthchecks, and interactive shell debugging will fail."
		fix = "Use exec-form arrays (no shell syntax) for Compose `command:` and `healthcheck:`, or choose a shell-enabled tag if shell scripts are required."
	case baseOSAlpineMusl:
		impact = "Alpine uses musl libc and BusyBox ash instead of glibc and GNU coreutils; `CMD-SHELL` healthchecks, custom `command:` flags, musl DNS/locale behavior, or glibc-linked binaries may break."
		fix = "Verify custom `command:` scripts, `CMD-SHELL` healthchecks, and DNS/locale behavior under BusyBox ash/musl, or use a Debian/glibc variant if glibc is required."
	default:
		impact = "Switching to Debian/glibc changes the C library, system packages, and default shell (`dash`/`bash` vs BusyBox `ash`), which can break shell scripts or flags in custom commands or healthchecks."
		fix = "Verify custom `command:` scripts, shell syntax, and `healthcheck:` commands against the Debian/glibc runtime."
	}

	evidence := []string{
		fmt.Sprintf("Base OS/libc family changed: %s -> %s", oldOS, newOS),
		fmt.Sprintf("Detected source: %s -> %s", oldSrc, newSrc),
	}

	return makeFinding(
		"BASE_OS_SHIFT",
		sev,
		svc,
		oldSnap,
		newSnap,
		fmt.Sprintf("Base OS/libc shifted: %s -> %s", oldOS, newOS),
		evidence,
		collide,
		impact,
		fix,
	), true
}
