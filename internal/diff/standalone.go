package diff

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

func evaluateStandalone(oldSnap, newSnap *ImageSnapshot) []Finding {
	var out []Finding
	if oldSnap.User != newSnap.User {
		out = append(out, makeFinding("USER_UID_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Container USER changed",
			[]string{fmt.Sprintf("USER changed: %q -> %q", dispEmpty(oldSnap.User, "root (default)"), dispEmpty(newSnap.User, "root (default)"))},
			"", "Bind-mounted host directories or volume files owned by the previous UID may fail with EACCES.",
			"Verify volume ownership or set explicit `user:` if needed."))
	}
	if !reflect.DeepEqual(oldSnap.Entrypoint, newSnap.Entrypoint) {
		out = append(out, makeFinding("ENTRYPOINT_CHANGED", SeverityMedium, "", oldSnap, newSnap,
			"Container ENTRYPOINT changed",
			[]string{fmt.Sprintf("ENTRYPOINT changed: %v -> %v", oldSnap.Entrypoint, newSnap.Entrypoint)},
			"", "Custom command arguments may be passed to a different binary or wrapper script.",
			"Check any custom `command:` flags against the new entrypoint."))
	}
	if !reflect.DeepEqual(oldSnap.Cmd, newSnap.Cmd) {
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
	if oldSnap.WorkingDir != newSnap.WorkingDir {
		out = append(out, makeFinding("WORKDIR_CHANGED", SeverityInfo, "", oldSnap, newSnap,
			"Container WORKDIR changed",
			[]string{fmt.Sprintf("WORKDIR changed: %q -> %q", dispEmpty(oldSnap.WorkingDir, "/"), dispEmpty(newSnap.WorkingDir, "/"))},
			"", "Relative paths in custom commands resolve from a new directory.", ""))
	}
	if !reflect.DeepEqual(oldSnap.Healthcheck, newSnap.Healthcheck) {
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
	return t
}
