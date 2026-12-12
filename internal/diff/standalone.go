package diff

import (
	"fmt"
	"sort"
	"strings"
)

func evaluateStandalone(oldSnap, newSnap *ImageSnapshot) []Finding {
	var out []Finding
	if normUser(oldSnap.User) != normUser(newSnap.User) {
		out = append(out, makeFinding("USER_UID_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Container USER changed",
			[]string{fmt.Sprintf("USER changed: %q -> %q", dispEmpty(oldSnap.User, "root (default)"), dispEmpty(newSnap.User, "root (default)"))},
			"", "Bind-mounted host directories or volume files owned by the previous UID may fail with EACCES.",
			"Verify volume ownership or set explicit `user:` if needed."))
	}
	if !stringSlicesEqual(oldSnap.Entrypoint, newSnap.Entrypoint) {
		out = append(out, makeFinding("ENTRYPOINT_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Container ENTRYPOINT changed",
			[]string{fmt.Sprintf("ENTRYPOINT changed: %v -> %v", oldSnap.Entrypoint, newSnap.Entrypoint)},
			"", "Custom command arguments may be passed to a different binary or wrapper script.",
			"Check any custom `command:` flags against the new entrypoint."))
	}
	if !stringSlicesEqual(oldSnap.Cmd, newSnap.Cmd) {
		out = append(out, makeFinding("CMD_CHANGED", SeverityInfo, "", oldSnap, newSnap,
			"Default CMD changed",
			[]string{fmt.Sprintf("CMD changed: %v -> %v", oldSnap.Cmd, newSnap.Cmd)},
			"", "Default startup arguments changed when no custom command is supplied.", ""))
	}
	for _, v := range sortedMapDiff(oldSnap.Volumes, newSnap.Volumes) {
		out = append(out, makeFinding("VOLUME_PATH_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Declared VOLUME set changed", []string{v}, "",
			"Data persistence paths or anonymous volume creation changed.",
			"Align volume mounts with the image's declared VOLUME paths."))
	}
	for _, p := range sortedMapDiff(oldSnap.ExposedPorts, newSnap.ExposedPorts) {
		out = append(out, makeFinding("EXPOSED_PORT_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Declared EXPOSE ports changed", []string{p}, "",
			"Default listening port may have shifted.", "Verify reverse-proxy or host port mappings."))
	}
	if normWorkdir(oldSnap.WorkingDir) != normWorkdir(newSnap.WorkingDir) {
		out = append(out, makeFinding("WORKDIR_CHANGED", SeverityInfo, "", oldSnap, newSnap,
			"Container WORKDIR changed",
			[]string{fmt.Sprintf("WORKDIR changed: %q -> %q", normWorkdir(oldSnap.WorkingDir), normWorkdir(newSnap.WorkingDir))},
			"", "Relative paths in custom commands resolve from a new directory.", ""))
	}
	if !healthcheckEqual(oldSnap.Healthcheck, newSnap.Healthcheck) {
		out = append(out, makeFinding("HEALTHCHECK_CHANGED", SeverityInfo, "", oldSnap, newSnap,
			"Built-in HEALTHCHECK changed",
			[]string{"Image HEALTHCHECK definition was added, modified, or removed"},
			"", "Orchestrators relying on image-defined healthchecks may behave differently.", ""))
	}
	if normSignal(oldSnap.StopSignal) != normSignal(newSnap.StopSignal) {
		out = append(out, makeFinding("STOPSIGNAL_CHANGED", SeverityInfo, "", oldSnap, newSnap,
			"Container STOPSIGNAL changed",
			[]string{fmt.Sprintf("STOPSIGNAL changed: %s -> %s", normSignal(oldSnap.StopSignal), normSignal(newSnap.StopSignal))},
			"", "Graceful shutdown signal changed.", ""))
	}
	keys := unionKeys(oldSnap.Env, newSnap.Env)
	for _, k := range keys {
		if isIgnoredEnvKey(k) {
			continue
		}
		ov, okO := oldSnap.Env[k]
		nv, okN := newSnap.Env[k]
		switch {
		case okO && okN && ov != nv:
			out = append(out, makeFinding("ENV_DEFAULT_CHANGED", SeverityMedium, "", oldSnap, newSnap,
				fmt.Sprintf("Env default %s changed", k),
				[]string{fmt.Sprintf("ENV %s changed: %s -> %s", k, ov, nv)},
				"", "Default runtime configuration changed.", fmt.Sprintf("Pin %s explicitly if previous default is required.", k)))
		case okO && !okN:
			out = append(out, makeFinding("ENV_DEFAULT_REMOVED", SeverityMedium, "", oldSnap, newSnap,
				fmt.Sprintf("Env default %s removed", k),
				[]string{fmt.Sprintf("ENV %s removed (was %s)", k, ov)},
				"", "Image no longer sets this environment default.", ""))
		case !okO && okN:
			out = append(out, makeFinding("ENV_DEFAULT_CHANGED", SeverityInfo, "", oldSnap, newSnap,
				fmt.Sprintf("Env default %s added", k),
				[]string{fmt.Sprintf("ENV %s added: %s", k, nv)},
				"", "New default environment variable introduced.", ""))
		}
	}

	// Rule 13: MAJOR_VERSION_BUMP / IMAGE_REPO_CHANGED
	oldRepo := normalizeRepoIdentity(oldSnap)
	newRepo := normalizeRepoIdentity(newSnap)
	if oldRepo != newRepo {
		out = append(out, makeFinding("IMAGE_REPO_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			fmt.Sprintf("Image repository changed: %s -> %s", oldRepo, newRepo),
			[]string{fmt.Sprintf("Repository changed from %s to %s", oldRepo, newRepo)},
			"",
			"Cross-repository migrations (e.g. mysql -> mariadb, redis -> valkey) may have subtle config or on-disk differences.",
			"Review upstream migration guide before starting against existing volumes."))
	} else {
		oldMaj, okO := extractSnapshotMajor(oldRepo, oldSnap)
		newMaj, okN := extractSnapshotMajor(newRepo, newSnap)
		if okO && okN && newMaj > oldMaj {
			sev := SeverityInfo
			impact := fmt.Sprintf("Image major version increased (%d -> %d); review upstream changelog for app-level breaking changes.", oldMaj, newMaj)
			if isStatefulDatabaseRepo(newRepo) {
				sev = SeverityHigh
				impact = fmt.Sprintf("Stateful database major upgrade (%d -> %d) typically requires logical dump/restore or offline upgrade tooling.", oldMaj, newMaj)
			}
			out = append(out, makeFinding("MAJOR_VERSION_BUMP", sev, "", oldSnap, newSnap,
				fmt.Sprintf("Major version bump: %d -> %d", oldMaj, newMaj),
				[]string{fmt.Sprintf("Image major version jumped: %d -> %d", oldMaj, newMaj)},
				"", impact, "Back up persistent volumes and check upstream major-upgrade notes."))
		}
	}

	// Rule 14: UNPINNED_TAG
	if isUnpinned(oldSnap) || isUnpinned(newSnap) {
		out = append(out, makeFinding("UNPINNED_TAG", SeverityInfo, "", oldSnap, newSnap,
			"Unpinned image tag",
			[]string{"Current or target reference uses `:latest` or omits an explicit tag/digest"},
			"", "Unpinned tag; results reflect remote registry state at time of run.",
			"Pin explicit version tags (or run `dockflight lock`) for reproducible checks."))
	}
	return out
}

func sortedMapDiff(oldM, newM map[string]bool) []string {
	var ev []string
	var all []string
	seen := map[string]bool{}
	for k := range oldM {
		seen[k] = true
		all = append(all, k)
	}
	for k := range newM {
		if !seen[k] {
			all = append(all, k)
		}
	}
	sort.Strings(all)
	for _, k := range all {
		if oldM[k] && !newM[k] {
			ev = append(ev, fmt.Sprintf("Removed: %s", k))
		} else if !oldM[k] && newM[k] {
			ev = append(ev, fmt.Sprintf("Added: %s", k))
		}
	}
	return ev
}

func unionKeys(a, b map[string]string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for k := range a {
		seen[k] = true
		out = append(out, k)
	}
	for k := range b {
		if !seen[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func dispEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func normSignal(s string) string {
	t := strings.ToUpper(strings.TrimSpace(s))
	if t == "" {
		return "SIGTERM"
	}
	switch t {
	case "1", "HUP":
		return "SIGHUP"
	case "2", "INT":
		return "SIGINT"
	case "3", "QUIT":
		return "SIGQUIT"
	case "4", "ILL":
		return "SIGILL"
	case "5", "TRAP":
		return "SIGTRAP"
	case "6", "ABRT", "IOT":
		return "SIGABRT"
	case "7", "BUS":
		return "SIGBUS"
	case "8", "FPE":
		return "SIGFPE"
	case "9", "KILL":
		return "SIGKILL"
	case "10", "USR1":
		return "SIGUSR1"
	case "11", "SEGV":
		return "SIGSEGV"
	case "12", "USR2":
		return "SIGUSR2"
	case "13", "PIPE":
		return "SIGPIPE"
	case "14", "ALRM":
		return "SIGALRM"
	case "15", "TERM":
		return "SIGTERM"
	case "16", "STKFLT":
		return "SIGSTKFLT"
	case "17", "CHLD", "CLD":
		return "SIGCHLD"
	case "18", "CONT":
		return "SIGCONT"
	case "19", "STOP":
		return "SIGSTOP"
	case "20", "TSTP":
		return "SIGTSTP"
	case "21", "TTIN":
		return "SIGTTIN"
	case "22", "TTOU":
		return "SIGTTOU"
	case "23", "URG":
		return "SIGURG"
	case "24", "XCPU":
		return "SIGXCPU"
	case "25", "XFSZ":
		return "SIGXFSZ"
	case "26", "VTALRM":
		return "SIGVTALRM"
	case "27", "PROF":
		return "SIGPROF"
	case "28", "WINCH":
		return "SIGWINCH"
	case "29", "IO", "POLL":
		return "SIGIO"
	case "30", "PWR":
		return "SIGPWR"
	case "31", "SYS":
		return "SIGSYS"
	}
	if !strings.HasPrefix(t, "SIG") && len(t) > 0 && t[0] >= 'A' && t[0] <= 'Z' {
		return "SIG" + t
	}
	return t
}
