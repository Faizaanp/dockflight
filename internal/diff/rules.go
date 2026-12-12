package diff

import (
	"fmt"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

func formatPlatformSpec(p PlatformSpec) string {
	if p.Variant != "" {
		return fmt.Sprintf("%s/%s/%s", p.OS, p.Arch, p.Variant)
	}
	return fmt.Sprintf("%s/%s", p.OS, p.Arch)
}

func evalPlatformDropped(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) Finding {
	svc := ""
	if spec != nil {
		svc = spec.Name
	}
	target := formatPlatformSpec(newSnap.TargetPlatform)
	var avail []string
	seen := map[string]bool{}
	for _, p := range newSnap.AvailablePlatforms {
		if p.OS != "" {
			fp := formatPlatformSpec(p)
			if !seen[fp] {
				seen[fp] = true
				avail = append(avail, fp)
			}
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

	oldRepo := normalizeRepoIdentity(oldSnap)
	newRepo := normalizeRepoIdentity(newSnap)
	sameRepo := oldRepo == newRepo
	oldMaj, okMajO := extractSnapshotMajor(oldRepo, oldSnap)
	newMaj, okMajN := extractSnapshotMajor(newRepo, newSnap)
	isMajorBump := sameRepo && okMajO && okMajN && newMaj > oldMaj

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
						if !oldSnap.Volumes[newV] && path.Clean(nv) != "/" && (isWithinMount(nv, newV) || isWithinMount(newV, nv)) {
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
				// NF1: Suppress ONLY when a new declared VOLUME is a true parent replacement
				// covering the old VOLUME AND covered by the same Compose mount
				// (e.g. Postgres 17->18: /var/lib/postgresql/data ⊂ /var/lib/postgresql).
				// Sibling moves like /data/db -> /data/store under mount /data are NOT suppressed.
				coveredByParentReplacement := false
				var parentReplacementVol string
				for _, nv := range newVolList {
					if !oldSnap.Volumes[nv] && isWithinMount(ov, nv) {
						parentReplacementVol = nv
						if isWithinMount(nv, mnt.Target) {
							coveredByParentReplacement = true
							break
						}
					}
				}
				if coveredByParentReplacement {
					continue
				}
				// If the user explicitly pinned a path-like ENV key (e.g. PGDATA=/var/lib/postgresql/data)
				// whose old path is covered by this mount while the image generalized the VOLUME to a parent
				// directory, emit INFO instead of a false-positive HIGH + MEDIUM.
				if parentReplacementVol != "" {
					pinnedKey := ""
					for _, k := range unionKeys(oldSnap.Env, newSnap.Env) {
						if spec.ContainerEnvKeys[k] && !isIgnoredEnvKey(k) {
							if ovEnv, okO := oldSnap.Env[k]; okO && isPathLikeEnv(k, ovEnv) &&
								isWithinMount(ovEnv, mnt.Target) &&
								(isWithinMount(ovEnv, ov) || isWithinMount(ov, ovEnv)) {
								pinnedKey = k
								break
							}
						}
					}
					if pinnedKey != "" {
						groupedNewVols[parentReplacementVol] = true
						out = append(out, makeFinding("VOLUME_PATH_CHANGED", SeverityInfo, spec.Name, oldSnap, newSnap,
							fmt.Sprintf("Image generalized VOLUME %s to %s (pinned via %s)", ov, parentReplacementVol, pinnedKey),
							[]string{fmt.Sprintf("Image replaced VOLUME %s with %s while `%s` is pinned in Compose", ov, parentReplacementVol, pinnedKey)},
							fmt.Sprintf("volumes mount `%s` with explicit `%s` override", mnt.Target, pinnedKey),
							"Your explicit environment override keeps data in the mounted path; Docker may still create an anonymous volume for the parent path if not migrated.",
							fmt.Sprintf("When ready, migrate your mount target to `%s` and remove the `%s` pin.", parentReplacementVol, pinnedKey)))
						continue
					}
				}
				// NF3: If the image dropped VOLUME metadata while keeping WORKDIR equal to
				// the removed volume path inside the user's mount (e.g. Redis 7 -> 8 keeping WORKDIR /data),
				// downgrade to INFO even if unrelated volumes were added elsewhere.
				if newSnap.WorkingDir != "" && normWorkdir(newSnap.WorkingDir) == path.Clean(ov) && isWithinMount(normWorkdir(newSnap.WorkingDir), mnt.Target) {
					out = append(out, makeFinding("VOLUME_PATH_CHANGED", SeverityInfo, spec.Name, oldSnap, newSnap,
						fmt.Sprintf("Image stopped declaring VOLUME %s (WORKDIR still %s)", ov, normWorkdir(newSnap.WorkingDir)),
						[]string{fmt.Sprintf("Image no longer declares VOLUME %s, but WORKDIR remains %s inside mount %s", ov, normWorkdir(newSnap.WorkingDir), mnt.Target)},
						fmt.Sprintf("volumes mount `%s`", mnt.Target),
						"Your Compose mount still persists this path; the image only dropped the Dockerfile VOLUME declaration.",
						fmt.Sprintf("No mount change needed if data remains in `%s`; check upstream release notes to confirm.", normWorkdir(newSnap.WorkingDir))))
					continue
				}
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
	if normUser(oldSnap.User) != normUser(newSnap.User) && !spec.HasExplicitUser && len(spec.Mounts) > 0 {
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
	if !stringSlicesEqual(oldSnap.Entrypoint, newSnap.Entrypoint) {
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
	for _, k := range unionKeys(oldSnap.Env, newSnap.Env) {
		if isIgnoredEnvKey(k) || spec.ContainerEnvKeys[k] || rule2FiredKeys[k] {
			continue
		}
		ov, okO := oldSnap.Env[k]
		nv, okN := newSnap.Env[k]
		if okO && okN && ov != nv {
			sev := SeverityMedium
			impact := "Container will inherit the new upstream default value."
			fix := fmt.Sprintf("Set `%s=%s` in `environment:` if you depend on the previous default.", k, ov)
			if isPathLikeEnv(k, nv) || isPathLikeEnv(k, ov) {
				oldMnt, mO := matchingMount(ov, spec.Mounts)
				newMnt, mN := matchingMount(nv, spec.Mounts)
				inCmd := commandReferencesPath(spec.CommandArgs, ov) || commandReferencesPath(spec.CommandArgs, nv)
				if mO && mN && oldMnt.Target == newMnt.Target && !inCmd && isMajorBump && isStatefulDatabaseRepo(newRepo) {
					// NF2: Scoped to stateful databases where MAJOR_VERSION_BUMP is already HIGH:
					// both old and new data paths remain inside the same Compose mount during a major upgrade
					// (e.g. Postgres 17->18 fixed mount /var/lib/postgresql or 18->19 versioned subdir).
					sev = SeverityInfo
					impact = fmt.Sprintf("Both old and new %s paths remain inside mount %s (versioned subdirectory change during major upgrade).", k, newMnt.Target)
					if k == "PGDATA" {
						fix = "Follow upstream Postgres major-upgrade steps (e.g. pg_dumpall/restore or pg_upgrade) rather than pinning the previous major's PGDATA directory."
					} else {
						fix = fmt.Sprintf("Follow upstream major-upgrade migration steps for %s rather than pinning the previous major's %s path.", newRepo, k)
					}
				} else if mO || mN || inCmd {
					sev = SeverityHigh
				} else {
					sev = SeverityInfo // Keeps unmounted JAVA_HOME / PYTHONHOME quiet.
				}
			}
			out = append(out, makeFinding("ENV_DEFAULT_CHANGED", sev, spec.Name, oldSnap, newSnap,
				fmt.Sprintf("Env default %s changed", k),
				[]string{fmt.Sprintf("ENV %s changed: %s -> %s", k, ov, nv)},
				fmt.Sprintf("`%s` is not overridden in `environment:` or `env_file:`", k),
				impact, fix))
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
	if len(spec.HealthDependents) > 0 && !healthcheckEqual(oldSnap.Healthcheck, newSnap.Healthcheck) {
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
	if normWorkdir(oldSnap.WorkingDir) != normWorkdir(newSnap.WorkingDir) && !spec.HasExplicitWorkdir && commandHasRelativePath(spec.CommandArgs) {
		out = append(out, makeFinding("WORKDIR_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
			"Image WORKDIR changed with relative command path",
			[]string{fmt.Sprintf("WORKDIR changed: %q -> %q", normWorkdir(oldSnap.WorkingDir), normWorkdir(newSnap.WorkingDir))},
			"Compose command: uses a relative path without explicit working_dir:",
			"Relative paths in `command:` will resolve from a different working directory.",
			"Set `working_dir:` explicitly in Compose or use absolute paths in `command:`."))
	}

	// Rule 11: CMD_CHANGED
	if !stringSlicesEqual(oldSnap.Cmd, newSnap.Cmd) && !spec.HasExplicitCommand && !spec.HasExplicitEntrypoint {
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
	if !sameRepo {
		out = append(out, makeFinding("IMAGE_REPO_CHANGED", SeverityMedium, spec.Name, oldSnap, newSnap,
			fmt.Sprintf("Image repository changed: %s -> %s", oldRepo, newRepo),
			[]string{fmt.Sprintf("Repository changed from %s to %s", oldRepo, newRepo)},
			"service switched upstream image repository",
			"Cross-repository migrations (e.g. mysql -> mariadb, redis -> valkey) may have subtle config or on-disk differences.",
			"Review upstream migration guide before starting against existing volumes."))
	} else if isMajorBump {
		sev := SeverityInfo
		impact := fmt.Sprintf("Image major version increased (%d -> %d); review upstream changelog for app-level breaking changes.", oldMaj, newMaj)
		fix := "Check upstream major-upgrade notes before deploying."
		if isStatefulDatabaseRepo(newRepo) {
			if len(spec.Mounts) > 0 {
				sev = SeverityHigh
				impact = fmt.Sprintf("Stateful database major upgrade (%d -> %d) typically requires logical dump/restore or offline upgrade tooling.", oldMaj, newMaj)
				fix = "Back up persistent volumes and check upstream major-upgrade notes."
			} else {
				impact = fmt.Sprintf("Stateful database major upgrade (%d -> %d) with no mounted volumes in Compose (ephemeral storage); review upstream changelog for protocol or config changes.", oldMaj, newMaj)
			}
		}
		out = append(out, makeFinding("MAJOR_VERSION_BUMP", sev, spec.Name, oldSnap, newSnap,
			fmt.Sprintf("Major version bump: %d -> %d", oldMaj, newMaj),
			[]string{fmt.Sprintf("Image major version jumped: %d -> %d", oldMaj, newMaj)},
			"", impact, fix))
	}

	// Rule 14: UNPINNED_TAG
	if isUnpinned(oldSnap) || isUnpinned(newSnap) {
		out = append(out, makeFinding("UNPINNED_TAG", SeverityInfo, spec.Name, oldSnap, newSnap,
			"Unpinned image tag",
			[]string{"Current or target reference uses `:latest` or omits an explicit tag/digest"},
			"", "Unpinned tag; results reflect remote registry state at time of run.",
			"Pin explicit version tags (or run `dockflight lock`) for reproducible checks."))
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

func normUser(u string) string {
	s := strings.TrimSpace(u)
	switch s {
	case "", "root", "0", "0:0", "root:root", "0:root", "root:0":
		return "0"
	default:
		return s
	}
}

func normWorkdir(w string) string {
	s := strings.TrimSpace(w)
	if s == "" {
		return "/"
	}
	return path.Clean(s)
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func healthcheckEqual(a, b *HealthcheckSpec) bool {
	aDisabled := a == nil || a.Disabled
	bDisabled := b == nil || b.Disabled
	if aDisabled && bDisabled {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func isUnpinned(snap *ImageSnapshot) bool {
	if snap.IsDigestPinned {
		return false
	}
	return !snap.HasExplicitTag || snap.Tag == "latest"
}
