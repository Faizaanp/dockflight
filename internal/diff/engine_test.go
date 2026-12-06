package diff

import (
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"
)

func baseSnap(ref, repo, tag string) *ImageSnapshot {
	return &ImageSnapshot{
		Ref:               ref,
		Repository:        repo,
		Tag:               tag,
		HasExplicitTag:    tag != "" && tag != "latest",
		IndexDigest:       "sha256:i-" + repo + "-" + tag,
		ManifestDigest:    "sha256:m-" + repo + "-" + tag,
		TargetPlatform:    PlatformSpec{OS: "linux", Arch: "amd64"},
		PlatformSupported: true,
		OS:                "linux",
		Architecture:      "amd64",
		Env:               map[string]string{},
		Volumes:           map[string]bool{},
		ExposedPorts:      map[string]bool{},
	}
}

func hasRule(findings []Finding, id string, sev Severity) bool {
	for _, f := range findings {
		if f.RuleID == id && f.Severity == sev {
			return true
		}
	}
	return false
}

func loadConfigFixtureSnap(t *testing.T, relPath, ref, repo, tag string) *ImageSnapshot {
	t.Helper()
	raw, err := os.ReadFile(relPath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", relPath, err)
	}
	var cfg struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
		Config       struct {
			User         string              `json:"User"`
			Env          []string            `json:"Env"`
			Entrypoint   []string            `json:"Entrypoint"`
			Cmd          []string            `json:"Cmd"`
			WorkingDir   string              `json:"WorkingDir"`
			Volumes      map[string]struct{} `json:"Volumes"`
			ExposedPorts map[string]struct{} `json:"ExposedPorts"`
			StopSignal   string              `json:"StopSignal"`
		} `json:"config"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", relPath, err)
	}
	snap := baseSnap(ref, repo, tag)
	snap.OS = cfg.OS
	snap.Architecture = cfg.Architecture
	snap.Variant = cfg.Variant
	snap.User = cfg.Config.User
	snap.Entrypoint = cfg.Config.Entrypoint
	snap.Cmd = cfg.Config.Cmd
	snap.WorkingDir = cfg.Config.WorkingDir
	snap.StopSignal = cfg.Config.StopSignal
	for _, kv := range cfg.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			snap.Env[k] = v
		}
	}
	for v := range cfg.Config.Volumes {
		snap.Volumes[path.Clean(v)] = true
	}
	for p := range cfg.Config.ExposedPorts {
		if !strings.Contains(p, "/") {
			p += "/tcp"
		}
		snap.ExposedPorts[strings.ToLower(p)] = true
	}
	return snap
}

func TestEngineAllMandatoryM1Rules(t *testing.T) {
	// 1. Postgres 17 -> 18 on old /var/lib/postgresql/data mount -> grouped DATA_PATH_OUTSIDE_MOUNT (CRITICAL) + MAJOR_VERSION_BUMP (HIGH)
	pg17 := baseSnap("postgres:17", "library/postgres", "17")
	pg17.Env["PGDATA"] = "/var/lib/postgresql/data"
	pg17.Volumes["/var/lib/postgresql/data"] = true
	pg18 := baseSnap("postgres:18", "library/postgres", "18")
	pg18.Env["PGDATA"] = "/var/lib/postgresql/18/docker"
	pg18.Volumes["/var/lib/postgresql"] = true

	oldMountSpec := &ServiceSpec{
		Name: "db", ComposeFile: "compose.yaml",
		Mounts: []MountSpec{{Target: "/var/lib/postgresql/data", Type: "volume"}},
		ContainerEnvKeys: map[string]bool{}, MappedContainerPorts: map[string]bool{},
	}
	f1 := Evaluate(pg17, pg18, oldMountSpec)
	if !hasRule(f1, "DATA_PATH_OUTSIDE_MOUNT", SeverityCritical) || !hasRule(f1, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("pg17->18 old mount expected CRITICAL DATA_PATH_OUTSIDE_MOUNT + HIGH MAJOR_VERSION_BUMP, got %+v", f1)
	}
	// Verify VOLUME_PATH_CHANGED was grouped into DATA_PATH_OUTSIDE_MOUNT rather than duplicated
	for _, f := range f1 {
		if f.RuleID == "VOLUME_PATH_CHANGED" {
			t.Fatalf("expected correlated VOLUME change to be grouped into DATA_PATH_OUTSIDE_MOUNT, got separate %+v", f)
		}
	}

	// 2. Postgres 17 -> 18 when new.yml ALREADY updated mount to /var/lib/postgresql -> NO CRITICAL finding!
	fixedMountSpec := &ServiceSpec{
		Name: "db", ComposeFile: "compose.yaml",
		Mounts: []MountSpec{{Target: "/var/lib/postgresql", Type: "volume"}},
		ContainerEnvKeys: map[string]bool{}, MappedContainerPorts: map[string]bool{},
	}
	f2 := Evaluate(pg17, pg18, fixedMountSpec)
	for _, f := range f2 {
		if f.Severity == SeverityCritical {
			t.Fatalf("expected zero CRITICAL findings when mount already updated to /var/lib/postgresql, got %+v", f)
		}
	}

	// 3. No-op update (same digest + supported platform) -> zero findings
	pg17Clone := *pg17
	if fNoop := Evaluate(pg17, &pg17Clone, oldMountSpec); len(fNoop) != 0 {
		t.Fatalf("expected 0 findings on identical digest fast-path, got %+v", fNoop)
	}
	// Multi-arch tag where IndexDigest differs but resolved platform ManifestDigest matches -> zero findings
	multiA := baseSnap("nginx:1.27", "library/nginx", "1.27")
	multiB := baseSnap("nginx:1.27.1", "library/nginx", "1.27.1")
	multiB.ManifestDigest = multiA.ManifestDigest
	if fMulti := Evaluate(multiA, multiB, oldMountSpec); len(fMulti) != 0 {
		t.Fatalf("expected 0 findings on identical ManifestDigest fast-path, got %+v", fMulti)
	}

	// 4. OpenJDK 17 -> 21 unmounted JAVA_HOME change -> INFO (not HIGH!)
	jdk17 := baseSnap("eclipse-temurin:17", "library/eclipse-temurin", "17")
	jdk17.Env["JAVA_HOME"] = "/opt/java/openjdk-17"
	jdk21 := baseSnap("eclipse-temurin:21", "library/eclipse-temurin", "21")
	jdk21.Env["JAVA_HOME"] = "/opt/java/openjdk-21"
	appSpec := &ServiceSpec{Name: "app", ContainerEnvKeys: map[string]bool{}, MappedContainerPorts: map[string]bool{}}
	fJdk := Evaluate(jdk17, jdk21, appSpec)
	if !hasRule(fJdk, "ENV_DEFAULT_CHANGED", SeverityInfo) || hasRule(fJdk, "ENV_DEFAULT_CHANGED", SeverityHigh) {
		t.Fatalf("expected unmounted JAVA_HOME change to be INFO, got %+v", fJdk)
	}
	// If command args reference JAVA_HOME path -> escalated to HIGH
	jdkCmdSpec := &ServiceSpec{
		Name: "app", HasExplicitCommand: true, CommandArgs: []string{"/opt/java/openjdk-17/bin/java", "-jar", "app.jar"},
		ContainerEnvKeys: map[string]bool{}, MappedContainerPorts: map[string]bool{},
	}
	if !hasRule(Evaluate(jdk17, jdk21, jdkCmdSpec), "ENV_DEFAULT_CHANGED", SeverityHigh) {
		t.Fatal("expected HIGH ENV_DEFAULT_CHANGED when CommandArgs references changed path env")
	}

	// 5. Numeric UID shift: bind mount (CRITICAL), named volume (HIGH), non-numeric user (MEDIUM)
	uOld := baseSnap("app:1", "org/app", "1")
	uOld.User = "1000"
	uNew := baseSnap("app:2", "org/app", "2")
	uNew.User = "10001"
	if !hasRule(Evaluate(uOld, uNew, &ServiceSpec{Mounts: []MountSpec{{Target: "/data", Type: "bind"}}}), "USER_UID_CHANGED", SeverityCritical) {
		t.Fatal("expected CRITICAL USER_UID_CHANGED with bind mount")
	}
	if !hasRule(Evaluate(uOld, uNew, &ServiceSpec{Mounts: []MountSpec{{Target: "/data", Type: "volume"}}}), "USER_UID_CHANGED", SeverityHigh) {
		t.Fatal("expected HIGH USER_UID_CHANGED with named volume")
	}
	uNamed := *uNew
	uNamed.User = "appuser"
	if !hasRule(Evaluate(uOld, &uNamed, &ServiceSpec{Mounts: []MountSpec{{Target: "/data", Type: "bind"}}}), "USER_UID_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM USER_UID_CHANGED when user is non-numeric")
	}
	if hasRule(Evaluate(uOld, uNew, &ServiceSpec{HasExplicitUser: true, Mounts: []MountSpec{{Target: "/data", Type: "bind"}}}), "USER_UID_CHANGED", SeverityCritical) {
		t.Fatal("expected USER_UID_CHANGED to be suppressed when Compose sets explicit user:")
	}

	// 6. Entrypoint change with command: set (HIGH), dropped to INFO when entrypoint: also set + secret safety
	eOld := baseSnap("cli:1", "org/cli", "1")
	eOld.Entrypoint = []string{"/entrypoint-v1.sh"}
	eNew := baseSnap("cli:2", "org/cli", "2")
	eNew.Entrypoint = []string{"/usr/bin/app"}
	secretCmd := "--token=RAW_SECRET_ARG_VALUE_XYZ"
	fEntry := Evaluate(eOld, eNew, &ServiceSpec{HasExplicitCommand: true, CommandArgs: []string{secretCmd}})
	if !hasRule(fEntry, "ENTRYPOINT_CHANGED", SeverityHigh) {
		t.Fatal("expected HIGH ENTRYPOINT_CHANGED when command: set without entrypoint:")
	}
	for _, f := range fEntry {
		if strings.Contains(f.ComposeCollide, secretCmd) {
			t.Fatalf("SECURITY VIOLATION: Rule 5 ComposeCollide leaked raw CommandArgs: %q", f.ComposeCollide)
		}
	}
	if !hasRule(Evaluate(eOld, eNew, &ServiceSpec{HasExplicitCommand: true, HasExplicitEntrypoint: true}), "ENTRYPOINT_CHANGED", SeverityInfo) {
		t.Fatal("expected INFO ENTRYPOINT_CHANGED when entrypoint: is explicitly set in Compose")
	}

	// 7. Exposed port removed -> MEDIUM if oldSnap declared EXPOSE, skipped if oldSnap never declared EXPOSE
	pOld := baseSnap("web:1", "org/web", "1")
	pOld.ExposedPorts["80/tcp"] = true
	pNew := baseSnap("web:2", "org/web", "2")
	pNew.ExposedPorts["8080/tcp"] = true
	portSpec := &ServiceSpec{MappedContainerPorts: map[string]bool{"80/tcp": true}}
	if !hasRule(Evaluate(pOld, pNew, portSpec), "EXPOSED_PORT_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM EXPOSED_PORT_CHANGED")
	}
	pOldNoExpose := baseSnap("web:1", "org/web", "1")
	if hasRule(Evaluate(pOldNoExpose, pNew, portSpec), "EXPOSED_PORT_CHANGED", SeverityMedium) {
		t.Fatal("must skip EXPOSED_PORT_CHANGED when oldSnap never declared EXPOSE")
	}

	// 8. Healthcheck removed with service_healthy dependent -> HIGH, modified -> MEDIUM
	hOld := baseSnap("db:1", "org/db", "1")
	hOld.Healthcheck = &HealthcheckSpec{Test: []string{"CMD-SHELL", "pg_isready"}}
	hNew := baseSnap("db:2", "org/db", "2")
	if !hasRule(Evaluate(hOld, hNew, &ServiceSpec{HealthDependents: []string{"api"}}), "HEALTHCHECK_CHANGED", SeverityHigh) {
		t.Fatal("expected HIGH HEALTHCHECK_CHANGED when healthcheck removed with dependent")
	}
	hMod := baseSnap("db:3", "org/db", "3")
	hMod.Healthcheck = &HealthcheckSpec{Test: []string{"CMD-SHELL", "pg_isready -U postgres"}}
	if !hasRule(Evaluate(hOld, hMod, &ServiceSpec{HealthDependents: []string{"api"}}), "HEALTHCHECK_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM HEALTHCHECK_CHANGED when healthcheck modified with dependent")
	}

	// 9. Dropped platform -> CRITICAL (even if digests happen to match)
	noArm := baseSnap("app:2", "org/app", "2")
	noArm.IndexDigest = uOld.IndexDigest
	noArm.ManifestDigest = uOld.ManifestDigest
	noArm.PlatformSupported = false
	if !hasRule(Evaluate(uOld, noArm, appSpec), "PLATFORM_DROPPED", SeverityCritical) {
		t.Fatal("expected CRITICAL PLATFORM_DROPPED")
	}

	// 10. CalVer skipped & cross-repo mysql:8 -> mariadb:11 emits IMAGE_REPO_CHANGED (MEDIUM)
	calOld := baseSnap("linuxserver/plex:2025.12", "linuxserver/plex", "2025.12")
	calNew := baseSnap("linuxserver/plex:2026.01", "linuxserver/plex", "2026.01")
	for _, f := range Evaluate(calOld, calNew, appSpec) {
		if f.RuleID == "MAJOR_VERSION_BUMP" {
			t.Fatalf("CalVer must not trigger MAJOR_VERSION_BUMP: %+v", f)
		}
	}
	mysql := baseSnap("mysql:8", "library/mysql", "8")
	maria := baseSnap("mariadb:11", "library/mariadb", "11")
	fSwap := Evaluate(mysql, maria, appSpec)
	if !hasRule(fSwap, "IMAGE_REPO_CHANGED", SeverityMedium) || hasRule(fSwap, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected IMAGE_REPO_CHANGED without MAJOR_VERSION_BUMP on mysql->mariadb, got %+v", fSwap)
	}

	// 11. Standalone diff mode (spec == nil) reports contract diffs cleanly
	fDiff := Evaluate(pg17, pg18, nil)
	if len(fDiff) == 0 || !strings.Contains(fDiff[0].DocsURL, "github.com/faizaanp/dockflight") {
		t.Fatalf("expected standalone diff findings with valid DocsURL, got %+v", fDiff)
	}
}

func TestEngineLiveCapturedPostgres17To18Fixtures(t *testing.T) {
	pg17 := loadConfigFixtureSnap(t, "../../testdata/configs/postgres17.json", "postgres:17", "library/postgres", "17")
	pg18 := loadConfigFixtureSnap(t, "../../testdata/configs/postgres18.json", "postgres:18", "library/postgres", "18")

	oldSpec := &ServiceSpec{
		Name:                 "db",
		ComposeFile:          "pg-upgrade.yml",
		Mounts:               []MountSpec{{Target: "/var/lib/postgresql/data", Type: "volume"}},
		ContainerEnvKeys:     map[string]bool{"POSTGRES_PASSWORD": true},
		MappedContainerPorts: map[string]bool{"5432/tcp": true},
	}
	findings := Evaluate(pg17, pg18, oldSpec)
	if !hasRule(findings, "DATA_PATH_OUTSIDE_MOUNT", SeverityCritical) {
		t.Fatalf("expected CRITICAL DATA_PATH_OUTSIDE_MOUNT from live postgres17->18 fixtures, got %+v", findings)
	}
	if !hasRule(findings, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected HIGH MAJOR_VERSION_BUMP from live postgres17->18 fixtures, got %+v", findings)
	}
	for _, f := range findings {
		if f.RuleID == "VOLUME_PATH_CHANGED" {
			t.Fatalf("expected correlated VOLUME change grouped into DATA_PATH_OUTSIDE_MOUNT, got %+v", f)
		}
		if f.RuleID == "ENV_DEFAULT_CHANGED" {
			t.Fatalf("expected ignored PG_MAJOR/PG_VERSION/PATH/LANG/GOSU_VERSION not to trigger ENV_DEFAULT_CHANGED, got %+v", f)
		}
	}

	// Fixed compose mount /var/lib/postgresql eliminates CRITICAL
	fixedSpec := &ServiceSpec{
		Name:                 "db",
		ComposeFile:          "pg-upgrade-fixed.yml",
		Mounts:               []MountSpec{{Target: "/var/lib/postgresql", Type: "volume"}},
		ContainerEnvKeys:     map[string]bool{"POSTGRES_PASSWORD": true},
		MappedContainerPorts: map[string]bool{"5432/tcp": true},
	}
	for _, f := range Evaluate(pg17, pg18, fixedSpec) {
		if f.Severity == SeverityCritical {
			t.Fatalf("expected zero CRITICAL findings with /var/lib/postgresql mount, got %+v", f)
		}
	}
}

func TestEngineSiblingMountBoundaryAndRemainingRules(t *testing.T) {
	// Sibling prefix /var/lib/postgresql-backup must NOT match mount /var/lib/postgresql
	sibOld := baseSnap("db:1", "org/db", "1")
	sibOld.Env["DATA_DIR"] = "/var/lib/postgresql/sub"
	sibNew := baseSnap("db:2", "org/db", "2")
	sibNew.Env["DATA_DIR"] = "/var/lib/postgresql-backup"
	sibSpec := &ServiceSpec{
		Name:   "db",
		Mounts: []MountSpec{{Target: "/var/lib/postgresql/", Type: "volume"}}, // trailing slash cleaned by POSIX path.Clean
	}
	if !hasRule(Evaluate(sibOld, sibNew, sibSpec), "DATA_PATH_OUTSIDE_MOUNT", SeverityCritical) {
		t.Fatal("expected DATA_PATH_OUTSIDE_MOUNT when path moves to sibling prefix /var/lib/postgresql-backup")
	}

	// Rule 3: VOLUME_PATH_CHANGED (HIGH removed mounted volume, MEDIUM new unmounted volume)
	vOld := baseSnap("svc:1", "org/svc", "1")
	vOld.Volumes["/var/lib/old"] = true
	vNew := baseSnap("svc:2", "org/svc", "2")
	vNew.Volumes["/var/lib/new"] = true
	vRes := Evaluate(vOld, vNew, &ServiceSpec{
		Name:   "svc",
		Mounts: []MountSpec{{Target: "/var/lib/old", Type: "volume"}},
	})
	if !hasRule(vRes, "VOLUME_PATH_CHANGED", SeverityHigh) || !hasRule(vRes, "VOLUME_PATH_CHANGED", SeverityMedium) {
		t.Fatalf("expected HIGH (removed mounted) and MEDIUM (new unmounted) VOLUME_PATH_CHANGED, got %+v", vRes)
	}

	// Rule 7: ENV_DEFAULT_REMOVED
	rOld := baseSnap("svc:1", "org/svc", "1")
	rOld.Env["FEATURE_FLAG"] = "true"
	rNew := baseSnap("svc:2", "org/svc", "2")
	if !hasRule(Evaluate(rOld, rNew, &ServiceSpec{Name: "svc"}), "ENV_DEFAULT_REMOVED", SeverityMedium) {
		t.Fatal("expected MEDIUM ENV_DEFAULT_REMOVED")
	}

	// Rule 10: WORKDIR_CHANGED + secret safety
	wOld := baseSnap("svc:1", "org/svc", "1")
	wOld.WorkingDir = "/app"
	wNew := baseSnap("svc:2", "org/svc", "2")
	wNew.WorkingDir = "/srv"
	secretRelArg := "./config.yml --secret=DO_NOT_ECHO"
	wRes := Evaluate(wOld, wNew, &ServiceSpec{
		Name:               "svc",
		HasExplicitCommand: true,
		CommandArgs:        []string{"./config.yml", "--secret=DO_NOT_ECHO"},
	})
	if !hasRule(wRes, "WORKDIR_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM WORKDIR_CHANGED")
	}
	for _, f := range wRes {
		if strings.Contains(f.ComposeCollide, "DO_NOT_ECHO") || strings.Contains(f.ComposeCollide, secretRelArg) {
			t.Fatalf("SECURITY VIOLATION: Rule 10 ComposeCollide leaked CommandArgs: %q", f.ComposeCollide)
		}
	}

	// Rule 11 & 12: CMD_CHANGED (MEDIUM without entrypoint, INFO with entrypoint) & STOPSIGNAL_CHANGED
	cOld := baseSnap("svc:1", "org/svc", "1")
	cOld.Cmd = []string{"serve"}
	cNew := baseSnap("svc:2", "org/svc", "2")
	cNew.Cmd = []string{"server", "--http"}
	cNew.StopSignal = "SIGQUIT"
	cRes := Evaluate(cOld, cNew, &ServiceSpec{Name: "svc"})
	if !hasRule(cRes, "CMD_CHANGED", SeverityMedium) || !hasRule(cRes, "STOPSIGNAL_CHANGED", SeverityInfo) {
		t.Fatalf("expected MEDIUM CMD_CHANGED and INFO STOPSIGNAL_CHANGED, got %+v", cRes)
	}
	cNew.Entrypoint = []string{"/entrypoint.sh"}
	cOld.Entrypoint = []string{"/entrypoint.sh"}
	if !hasRule(Evaluate(cOld, cNew, &ServiceSpec{Name: "svc"}), "CMD_CHANGED", SeverityInfo) {
		t.Fatal("expected INFO CMD_CHANGED when Entrypoint is non-empty")
	}

	// Rule 14: UNPINNED_TAG (:latest and omitted tag) stays INFO and exits 0 under --strict
	uLatestOld := baseSnap("redis:7", "library/redis", "7")
	uLatestNew := baseSnap("redis:latest", "library/redis", "latest")
	uLatestNew.HasExplicitTag = true
	uFindings := Evaluate(uLatestOld, uLatestNew, &ServiceSpec{Name: "cache"})
	if !hasRule(uFindings, "UNPINNED_TAG", SeverityInfo) {
		t.Fatalf("expected INFO UNPINNED_TAG for :latest, got %+v", uFindings)
	}
	if code := ComputeExitCode([]ServiceReport{{Service: "cache", Findings: uFindings}}, true); code != 0 {
		t.Fatalf("UNPINNED_TAG must exit 0 even under --strict, got %d", code)
	}
}
