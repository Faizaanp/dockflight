package diff

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

func evalPlatformDropped(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) Finding {
	svc := ""
	if spec != nil {
		svc = spec.Name
	}
	target := fmt.Sprintf("%s/%s", newSnap.TargetPlatform.OS, newSnap.TargetPlatform.Arch)
	var avail []string
	for _, p := range newSnap.AvailablePlatforms {
		if p.OS != "" {
			avail = append(avail, fmt.Sprintf("%s/%s", p.OS, p.Arch))
		}
	}
	ev := fmt.Sprintf("Target platform %s is missing from %s (available: %s)", target, newSnap.Ref, dispEmpty(strings.Join(avail, ", "), "none"))
	return makeFinding("PLATFORM_DROPPED", SeverityCritical, svc, oldSnap, newSnap,
		fmt.Sprintf("Target platform %s dropped", target), []string{ev}, "",
		"Container runtime will fail to pull or fail to execute with exec format error on this host.",
		"Choose a multi-arch tag that supports "+target+" or stay on a supported image release.")
}

func evaluateComposeRules(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding {
	var out []Finding
	groupedOldVols := map[string]bool{}
	groupedNewVols := map[string]bool{}
	rule2FiredKeys := map[string]bool{}

	var oldVolList, newVolList []string
	for v := range oldSnap.Volumes {
		oldVolList = append(oldVolList, v)
	}
	for v := range newSnap.Volumes {
		newVolList = append(newVolList, v)
	}
	sort.Strings(oldVolList)
	sort.Strings(newVolList)

	// Rule 2: DATA_PATH_OUTSIDE_MOUNT (grouped with correlated VOLUME changes)
	for _, k := range unionKeys(oldSnap.Env, newSnap.Env) {
		if isIgnoredEnvKey(k) || spec.ContainerEnvKeys[k] {
			continue
		}
		ov, okO := oldSnap.Env[k]
		nv, okN := newSnap.Env[k]
		if !okO || !okN || ov == nv || !isPathLikeEnv(k, nv) {
			continue
		}
		oldMnt, wasMounted := matchingMount(ov, spec.Mounts)
		_, stillMounted := matchingMount(nv, spec.Mounts)
		if wasMounted && !stillMounted {
			rule2FiredKeys[k] = true
			ev := []string{fmt.Sprintf("Env default %s changed: %s -> %s", k, ov, nv)}
			for _, oldV := range oldVolList {
				if !newSnap.Volumes[oldV] && isWithinMount(oldV, oldMnt.Target) {
					groupedOldVols[oldV] = true
					for _, newV := range newVolList {
						if !oldSnap.Volumes[newV] {
							groupedNewVols[newV] = true
							ev = append(ev, fmt.Sprintf("Declared VOLUME changed: %s -> %s", oldV, newV))
						}
					}
				}
			}
			impact := fmt.Sprintf("New data path %s writes outside mounted path %s (risking orphaned data or startup refusal).", nv, oldMnt.Target)
			fix := fmt.Sprintf("Back up data first, then update Compose mount target to cover %s (or pin %s=%s in `environment:` if supported upstream).", nv, k, ov)
			if k == "PGDATA" && strings.Contains(nv, "/var/lib/postgresql/") {
				impact = "Postgres 18+ entrypoint refuses to start when an old /var/lib/postgresql/data mount is present."
				fix = "Back up first (`pg_dumpall`), then mount `/var/lib/postgresql` (or pin `PGDATA=/var/lib/postgresql/data` during transition)."
			}
			out = append(out, makeFinding("DATA_PATH_OUTSIDE_MOUNT", SeverityCritical, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Data path %s moved outside Compose mount", k), ev,
				fmt.Sprintf("%s mounts `%s`", dispEmpty(spec.ComposeFile, "compose.yaml"), oldMnt.Target),
				impact, fix))
		}
	}

	// Rule 3: VOLUME_PATH_CHANGED (skipping volumes already grouped into Rule 2)
	for _, ov := range oldVolList {
		if !newSnap.Volumes[ov] && !groupedOldVols[ov] {
			if mnt, ok := matchingMount(ov, spec.Mounts); ok {
				out = append(out, makeFinding("VOLUME_PATH_CHANGED", SeverityHigh, spec.Name, oldSnap, newSnap,
					fmt.Sprintf("Mounted image VOLUME %s removed", ov),
					[]string{fmt.Sprintf("Image no longer declares VOLUME %s", ov)},
					fmt.Sprintf("volumes mount `%s`", mnt.Target),
					"Image may have moved its persistent storage directory elsewhere.",
					"Check upstream release notes and verify your volume target path."))
			}
		}
	}
	for _, nv := range newVolList {
		if !oldSnap.Volumes[nv] && !groupedNewVols[nv] {
			if _, ok := matchingMount(nv, spec.Mounts); !ok {
				out = append(out, makeFinding("VOLUME_PATH_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
					fmt.Sprintf("New unmounted VOLUME %s declared", nv),
					[]string{fmt.Sprintf("Image added VOLUME %s, not covered by any service mount", nv)},
					"no matching mount in `volumes:`",
					"Docker will silently create an anonymous volume at runtime, hiding state across container recreations.",
					fmt.Sprintf("Mount a named volume or bind path at `%s` if state should persist.", nv)))
			}
		}
	}

	// Rule 4: USER_UID_CHANGED
	if oldSnap.User != newSnap.User && !spec.HasExplicitUser && len(spec.Mounts) > 0 {
		sev := SeverityHigh
		for _, m := range spec.Mounts {
			if m.Type == "bind" {
				sev = SeverityCritical
				break
			}
		}
		note := ""
		if !isNumericUID(oldSnap.User) || !isNumericUID(newSnap.User) {
			sev = SeverityMedium
			note = " (non-numeric username on at least one side; exact UID lives inside /etc/passwd layer)"
		}
		out = append(out, makeFinding("USER_UID_CHANGED", sev, spec.Name, oldSnap, newSnap,
			"Container USER changed with mounted storage",
			[]string{fmt.Sprintf("USER changed: %q -> %q%s", dispEmpty(oldSnap.User, "root"), dispEmpty(newSnap.User, "root"), note)},
			"service has mounted storage and no explicit `user:` override",
			"Existing files in bind mounts or volumes may fail with permission denied (EACCES).",
			"Set `user:` explicitly in Compose or `chown` host/volume files to match the new UID."))
	}

	// Rule 5: ENTRYPOINT_CHANGED (ComposeCollide NEVER prints raw CommandArgs values)
	if !reflect.DeepEqual(oldSnap.Entrypoint, newSnap.Entrypoint) {
		sev := SeverityInfo
		collide := ""
		if spec.HasExplicitEntrypoint {
			sev = SeverityInfo
			collide = "Compose sets explicit `entrypoint:` (overrides image entrypoint)"
		} else if spec.HasExplicitCommand {
			sev = SeverityHigh
			collide = "Compose sets explicit command: without entrypoint:"
		}
		out = append(out, makeFinding("ENTRYPOINT_CHANGED", sev, spec.Name, oldSnap, newSnap,
			"Image ENTRYPOINT changed",
			[]string{fmt.Sprintf("ENTRYPOINT changed: %v -> %v", oldSnap.Entrypoint, newSnap.Entrypoint)},
			collide, "Service `command:` arguments are now passed to a different entrypoint binary/script.",
			"Verify `command:` arguments against the new image entrypoint."))
	}

	// Rule 6 & 7: ENV_DEFAULT_CHANGED & ENV_DEFAULT_REMOVED
	cmdJoined := strings.Join(spec.CommandArgs, " ")
	for _, k := range unionKeys(oldSnap.Env, newSnap.Env) {
		if isIgnoredEnvKey(k) || spec.ContainerEnvKeys[k] || rule2FiredKeys[k] {
			continue
		}
		ov, okO := oldSnap.Env[k]
		nv, okN := newSnap.Env[k]
		if okO && okN && ov != nv {
			sev := SeverityMedium
			if isPathLikeEnv(k, nv) || isPathLikeEnv(k, ov) {
				_, mO := matchingMount(ov, spec.Mounts)
				_, mN := matchingMount(nv, spec.Mounts)
				inCmd := (ov != "" && strings.Contains(cmdJoined, ov)) || (nv != "" && strings.Contains(cmdJoined, nv))
				if mO || mN || inCmd {
					sev = SeverityHigh
				} else {
					sev = SeverityInfo // Keeps unmounted JAVA_HOME / PYTHONHOME quiet.
				}
			}
			out = append(out, makeFinding("ENV_DEFAULT_CHANGED", sev, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Env default %s changed", k),
				[]string{fmt.Sprintf("ENV %s changed: %s -> %s", k, ov, nv)},
				fmt.Sprintf("`%s` is not overridden in `environment:` or `env_file:`", k),
				"Container will inherit the new upstream default value.",
				fmt.Sprintf("Set `%s=%s` in `environment:` if you depend on the previous default.", k, ov)))
		} else if okO && !okN {
			out = append(out, makeFinding("ENV_DEFAULT_REMOVED", SeverityMedium, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Env default %s removed", k),
				[]string{fmt.Sprintf("ENV %s removed (was %s)", k, ov)},
				fmt.Sprintf("`%s` is not set in `environment:` or `env_file:`", k),
				"Image no longer provides a default value for this variable.",
				fmt.Sprintf("Set `%s` explicitly in Compose `environment:` if your setup requires it.", k)))
		}
	}

	// Rule 8: EXPOSED_PORT_CHANGED (ONLY if oldSnap declared the port)
	var mapped []string
	for p := range spec.MappedContainerPorts {
		mapped = append(mapped, p)
	}
	sort.Strings(mapped)
	for _, mp := range mapped {
		if oldSnap.ExposedPorts[mp] && !newSnap.ExposedPorts[mp] {
			out = append(out, makeFinding("EXPOSED_PORT_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Image no longer declares port %s (likely port change)", mp),
				[]string{fmt.Sprintf("EXPOSE %s was present in %s and is absent in %s", mp, oldSnap.Ref, newSnap.Ref)},
				fmt.Sprintf("`ports:` maps container port `%s`", mp),
				"Published host port or reverse-proxy target may stop reaching the application.",
				"Check the new image's listening port and update `ports:` if it changed."))
		}
	}

	// Rule 9: HEALTHCHECK_CHANGED
	if len(spec.HealthDependents) > 0 && !reflect.DeepEqual(oldSnap.Healthcheck, newSnap.Healthcheck) {
		removed := oldSnap.Healthcheck != nil && !oldSnap.Healthcheck.Disabled &&
			(newSnap.Healthcheck == nil || newSnap.Healthcheck.Disabled)
		sev := SeverityMedium
		action := "modified"
		if removed {
			sev = SeverityHigh
			action = "removed"
		}
		out = append(out, makeFinding("HEALTHCHECK_CHANGED", sev, spec.Name, oldSnap, newSnap,
			fmt.Sprintf("Image HEALTHCHECK %s with dependent services", action),
			[]string{fmt.Sprintf("Image HEALTHCHECK was %s while services %v depend on `service_healthy`", action, spec.HealthDependents)},
			fmt.Sprintf("depended on with `condition: service_healthy` by %s", strings.Join(spec.HealthDependents, ", ")),
			"Dependent services may fail to start or hang waiting for health status.",
			"Define an explicit `healthcheck:` block on this service in Compose."))
	}

	// Rule 10: WORKDIR_CHANGED (ComposeCollide NEVER prints raw CommandArgs values)
	if oldSnap.WorkingDir != newSnap.WorkingDir && !spec.HasExplicitWorkdir && commandHasRelativePath(spec.CommandArgs) {
		out = append(out, makeFinding("WORKDIR_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
			"Image WORKDIR changed with relative command path",
			[]string{fmt.Sprintf("WORKDIR changed: %q -> %q", dispEmpty(oldSnap.WorkingDir, "/"), dispEmpty(newSnap.WorkingDir, "/"))},
			"Compose command: uses a relative path without explicit working_dir:",
			"Relative paths in `command:` will resolve from a different working directory.",
			"Set `working_dir:` explicitly in Compose or use absolute paths in `command:`."))
	}

	// Rule 11: CMD_CHANGED
	if !reflect.DeepEqual(oldSnap.Cmd, newSnap.Cmd) && !spec.HasExplicitCommand && !spec.HasExplicitEntrypoint {
		sev := SeverityInfo
		if len(newSnap.Entrypoint) == 0 {
			sev = SeverityMedium
		}
		out = append(out, makeFinding("CMD_CHANGED", sev, spec.Name, oldSnap, newSnap,
			"Image default CMD changed",
			[]string{fmt.Sprintf("CMD changed: %v -> %v", oldSnap.Cmd, newSnap.Cmd)},
			"no `command:` override in Compose",
			"Default startup flags or subcommand changed.", ""))
	}

	// Rule 12: STOPSIGNAL_CHANGED
	if normSignal(oldSnap.StopSignal) != normSignal(newSnap.StopSignal) {
		out = append(out, makeFinding("STOPSIGNAL_CHANGED", SeverityInfo, spec.Name, oldSnap, newSnap,
			"Container STOPSIGNAL changed",
			[]string{fmt.Sprintf("STOPSIGNAL changed: %s -> %s", normSignal(oldSnap.StopSignal), normSignal(newSnap.StopSignal))},
			"", "Docker will send a different shutdown signal on `docker compose down/stop`.", ""))
	}

	// Rule 13: MAJOR_VERSION_BUMP / IMAGE_REPO_CHANGED
	oldRepo := normalizeRepoIdentity(oldSnap)
	newRepo := normalizeRepoIdentity(newSnap)
	if oldRepo != newRepo {
		out = append(out, makeFinding("IMAGE_REPO_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
			fmt.Sprintf("Image repository changed: %s -> %s", oldRepo, newRepo),
			[]string{fmt.Sprintf("Repository changed from %s to %s", oldRepo, newRepo)},
			"service switched upstream image repository",
			"Cross-repository migrations (e.g. mysql -> mariadb, redis -> valkey) may have subtle config or on-disk differences.",
			"Review upstream migration guide before starting against existing volumes."))
	} else {
		oldMaj, okO := parseStrictMajor(oldSnap.Tag)
		newMaj, okN := parseStrictMajor(newSnap.Tag)
		if okO && okN && newMaj > oldMaj {
			sev := SeverityInfo
			impact := fmt.Sprintf("Image major version increased (%d -> %d); review upstream changelog for app-level breaking changes.", oldMaj, newMaj)
			if isStatefulDatabaseRepo(newRepo) {
				sev = SeverityHigh
				impact = fmt.Sprintf("Stateful database major upgrade (%d -> %d) typically requires logical dump/restore or offline upgrade tooling.", oldMaj, newMaj)
			}
			out = append(out, makeFinding("MAJOR_VERSION_BUMP", sev, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Major version bump: %d -> %d", oldMaj, newMaj),
				[]string{fmt.Sprintf("Image major version jumped: %d -> %d", oldMaj, newMaj)},
				"", impact, "Back up persistent volumes and check upstream major-upgrade notes."))
		}
	}

	// Rule 14: UNPINNED_TAG
	if isUnpinned(oldSnap) || isUnpinned(newSnap) {
		out = append(out, makeFinding("UNPINNED_TAG", SeverityInfo, spec.Name, oldSnap, newSnap,
			"Unpinned image tag",
			[]string{"Current or target reference uses `:latest` or omits an explicit tag/digest"},
			"", "Unpinned tag; results reflect remote registry state at time of run.",
			"Pin explicit version tags (or use `dockflight lock` in v0.3) for reproducible checks."))
	}

	return out
}

func isNumericUID(u string) bool {
	s := strings.TrimSpace(u)
	if s == "" {
		return true // empty == root (UID 0)
	}
	uidPart, _, _ := strings.Cut(s, ":")
	_, err := strconv.Atoi(uidPart)
	return err == nil
}

func isUnpinned(snap *ImageSnapshot) bool {
	if snap.IsDigestPinned {
		return false
	}
	return !snap.HasExplicitTag || snap.Tag == "latest"
}
