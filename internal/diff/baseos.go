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
		"-slim", "-bookworm", "-trixie", "-bullseye", "-buster", "-debian", "-ubuntu", "-jammy", "-noble", "-focal",
	}
)

func classifyBaseOS(snap *ImageSnapshot) string {
	family, _ := classifyBaseOSWithSource(snap)
	return family
}

func classifyBaseOSWithSource(snap *ImageSnapshot) (string, string) {
	if snap == nil {
		return "", ""
	}
	rawBase := strings.TrimSpace(snap.Labels["org.opencontainers.image.base.name"])
	baseLabel := strings.ToLower(rawBase)
	rawTag := strings.TrimSpace(snap.Tag)
	tag := strings.ToLower(rawTag)
	repo := normalizeRepoIdentity(snap)

	// 1. Check distroless first (so gcr.io/distroless/static-debian12 classifies as distroless, not debian/glibc).
	if strings.Contains(baseLabel, "distroless") {
		return baseOSDistroless, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
	}
	if strings.Contains(tag, "distroless") {
		return baseOSDistroless, fmt.Sprintf("tag %q", rawTag)
	}
	if strings.Contains(repo, "distroless") {
		return baseOSDistroless, fmt.Sprintf("repository %q", repo)
	}

	// 2. Check alpine/musl second.
	if strings.Contains(baseLabel, "alpine") {
		return baseOSAlpineMusl, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
	}
	if strings.Contains(tag, "alpine") {
		return baseOSAlpineMusl, fmt.Sprintf("tag %q", rawTag)
	}
	if repo == "library/alpine" || repo == "alpine" {
		return baseOSAlpineMusl, fmt.Sprintf("repository %q", repo)
	}

	// 3. Check debian/glibc third.
	for _, tok := range debianBaseLabelTokens {
		if strings.Contains(baseLabel, tok) {
			return baseOSDebianGlibc, fmt.Sprintf("label org.opencontainers.image.base.name=%q", rawBase)
		}
	}
	if tag == "slim" {
		return baseOSDebianGlibc, fmt.Sprintf("tag %q", rawTag)
	}
	for _, tok := range debianTagTokens {
		if strings.Contains(tag, tok) {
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
	if spec != nil {
		svc = spec.Name
		hasCmd = spec.HasExplicitCommand
	}
	hasShellHC := usesCmdShellHealthcheck(newSnap)

	sev := SeverityInfo
	if hasCmd || hasShellHC {
		sev = SeverityMedium
	}

	var collideParts []string
	if hasCmd {
		collideParts = append(collideParts, "Compose sets explicit `command:`")
	}
	if hasShellHC {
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
