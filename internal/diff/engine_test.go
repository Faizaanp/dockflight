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
		Mounts:           []MountSpec{{Target: "/var/lib/postgresql/data", Type: "volume"}},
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
		Mounts:           []MountSpec{{Target: "/var/lib/postgresql", Type: "volume"}},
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

func TestEngineAuditRegressions(t *testing.T) {
	// 1. Remediated Postgres 17 -> 18 (mount /var/lib/postgresql) & 18 -> 19:
	//    No VOLUME_PATH_CHANGED, ENV_DEFAULT_CHANGED downgraded to INFO with safe migration hint.
	pg17 := loadConfigFixtureSnap(t, "../../testdata/configs/postgres17.json", "postgres:17", "library/postgres", "17")
	pg18 := loadConfigFixtureSnap(t, "../../testdata/configs/postgres18.json", "postgres:18", "library/postgres", "18")
	fixedSpec := &ServiceSpec{
		Name:             "db",
		ComposeFile:      "pg-upgrade-fixed.yml",
		Mounts:           []MountSpec{{Target: "/var/lib/postgresql", Type: "volume"}},
		ContainerEnvKeys: map[string]bool{"POSTGRES_PASSWORD": true},
	}
	fFixed := Evaluate(pg17, pg18, fixedSpec)
	for _, f := range fFixed {
		if f.RuleID == "VOLUME_PATH_CHANGED" {
			t.Fatalf("expected VOLUME_PATH_CHANGED suppressed when new mount covers new VOLUME, got %+v", f)
		}
		if f.RuleID == "ENV_DEFAULT_CHANGED" {
			if f.Severity != SeverityInfo {
				t.Fatalf("expected INFO ENV_DEFAULT_CHANGED for versioned PGDATA inside mount, got %+v", f)
			}
			if strings.Contains(f.Fix, "PGDATA=/var/lib/postgresql/data") {
				t.Fatalf("must not suggest pinning old PGDATA on major upgrade: %q", f.Fix)
			}
		}
	}
	if !hasRule(fFixed, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected HIGH MAJOR_VERSION_BUMP, got %+v", fFixed)
	}

	// 2. Redis 7 -> 8 (VOLUME /data dropped, WORKDIR still /data) -> INFO, not HIGH
	r7 := baseSnap("redis:7", "library/redis", "7")
	r7.Volumes["/data"] = true
	r7.WorkingDir = "/data"
	r8 := baseSnap("redis:8", "library/redis", "8")
	r8.WorkingDir = "/data"
	fRedis := Evaluate(r7, r8, &ServiceSpec{
		Name:   "broker",
		Mounts: []MountSpec{{Target: "/data", Type: "volume"}},
	})
	if hasRule(fRedis, "VOLUME_PATH_CHANGED", SeverityHigh) {
		t.Fatalf("redis 7->8 must not emit HIGH VOLUME_PATH_CHANGED when WORKDIR is still /data: %+v", fRedis)
	}
	if !hasRule(fRedis, "VOLUME_PATH_CHANGED", SeverityInfo) {
		t.Fatalf("expected INFO VOLUME_PATH_CHANGED for redis 7->8 dropped VOLUME metadata, got %+v", fRedis)
	}

	// 3. M8: Rule 2 grouping must NOT swallow unrelated new VOLUME
	gOld := baseSnap("db:1", "org/db", "1")
	gOld.Env["DATA_DIR"] = "/var/lib/app/data"
	gOld.Volumes["/var/lib/app/data"] = true
	gNew := baseSnap("db:2", "org/db", "2")
	gNew.Env["DATA_DIR"] = "/var/lib/app/v2"
	gNew.Volumes["/var/lib/app"] = true
	gNew.Volumes["/var/cache/extra"] = true
	fGroup := Evaluate(gOld, gNew, &ServiceSpec{
		Name:   "db",
		Mounts: []MountSpec{{Target: "/var/lib/app/data", Type: "volume"}},
	})
	if !hasRule(fGroup, "DATA_PATH_OUTSIDE_MOUNT", SeverityCritical) {
		t.Fatalf("expected CRITICAL DATA_PATH_OUTSIDE_MOUNT, got %+v", fGroup)
	}
	if !hasRule(fGroup, "VOLUME_PATH_CHANGED", SeverityMedium) {
		t.Fatalf("expected unrelated new VOLUME /var/cache/extra to still emit MEDIUM VOLUME_PATH_CHANGED, got %+v", fGroup)
	}

	// 4. M9: Rule 6 command overlap must use path-boundary matching (/opt must not match /optimum/bin/app)
	optOld := baseSnap("app:1", "org/app", "1")
	optOld.Env["APP_HOME"] = "/opt"
	optNew := baseSnap("app:2", "org/app", "2")
	optNew.Env["APP_HOME"] = "/opt2"
	fOpt := Evaluate(optOld, optNew, &ServiceSpec{
		Name:               "app",
		HasExplicitCommand: true,
		CommandArgs:        []string{"/optimum/bin/app"},
	})
	if hasRule(fOpt, "ENV_DEFAULT_CHANGED", SeverityHigh) {
		t.Fatalf("/opt must not match /optimum/bin/app in command args: %+v", fOpt)
	}

	// 5. M10: DATABASE_URL and METADATA_HOST must be MEDIUM (config vars), not downgraded to INFO
	urlOld := baseSnap("app:1", "org/app", "1")
	urlOld.Env["DATABASE_URL"] = "postgres://localhost:5432/old"
	urlOld.Env["METADATA_HOST"] = "meta-v1"
	urlNew := baseSnap("app:2", "org/app", "2")
	urlNew.Env["DATABASE_URL"] = "postgres://localhost:5432/new"
	urlNew.Env["METADATA_HOST"] = "meta-v2"
	fURL := Evaluate(urlOld, urlNew, &ServiceSpec{Name: "app"})
	medCount := 0
	for _, f := range fURL {
		if f.RuleID == "ENV_DEFAULT_CHANGED" && f.Severity == SeverityMedium {
			medCount++
		}
	}
	if medCount != 2 {
		t.Fatalf("expected 2 MEDIUM ENV_DEFAULT_CHANGED for DATABASE_URL and METADATA_HOST, got %+v", fURL)
	}

	// 6. M11: Rule 10 detects --config=./prod.yml and bare filenames like app.jar
	wOld := baseSnap("app:1", "org/app", "1")
	wOld.WorkingDir = "/app"
	wNew := baseSnap("app:2", "org/app", "2")
	wNew.WorkingDir = "/srv"
	if !hasRule(Evaluate(wOld, wNew, &ServiceSpec{Name: "app", CommandArgs: []string{"serve", "--config=./prod.yml"}}), "WORKDIR_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM WORKDIR_CHANGED for --config=./prod.yml")
	}
	if !hasRule(Evaluate(wOld, wNew, &ServiceSpec{Name: "app", CommandArgs: []string{"java", "-jar", "app.jar"}}), "WORKDIR_CHANGED", SeverityMedium) {
		t.Fatal("expected MEDIUM WORKDIR_CHANGED for bare filename app.jar")
	}

	// 7. M3 + standalone cosmetics: diff mode emits MAJOR_VERSION_BUMP, IMAGE_REPO_CHANGED, UNPINNED_TAG,
	//    and suppresses root/0, ""/"/", NONE/absent, "15"/SIGTERM, nil/[]
	fDiffPG := Evaluate(pg17, pg18, nil)
	if !hasRule(fDiffPG, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected standalone diff postgres:17->18 to emit HIGH MAJOR_VERSION_BUMP, got %+v", fDiffPG)
	}
	cosOld := baseSnap("app:1", "org/app", "1")
	cosOld.User = "root"
	cosOld.WorkingDir = ""
	cosOld.Entrypoint = nil
	cosOld.StopSignal = "15"
	cosOld.Healthcheck = &HealthcheckSpec{Disabled: true}
	cosNew := baseSnap("app:1.1", "org/app", "1.1")
	cosNew.User = "0"
	cosNew.WorkingDir = "/"
	cosNew.Entrypoint = []string{}
	cosNew.StopSignal = "SIGTERM"
	cosNew.Healthcheck = nil
	if fCos := Evaluate(cosOld, cosNew, nil); len(fCos) != 0 {
		t.Fatalf("expected 0 cosmetic findings in standalone diff, got %+v", fCos)
	}

	// 8. 2-digit-year CalVer (ubuntu:24.04 -> 26.04) skipped
	ubOld := baseSnap("ubuntu:24.04", "library/ubuntu", "24.04")
	ubNew := baseSnap("ubuntu:26.04", "library/ubuntu", "26.04")
	for _, f := range Evaluate(ubOld, ubNew, &ServiceSpec{Name: "os"}) {
		if f.RuleID == "MAJOR_VERSION_BUMP" {
			t.Fatalf("ubuntu 24.04->26.04 CalVer must not trigger MAJOR_VERSION_BUMP: %+v", f)
		}
	}

	// 9. PLATFORM_DROPPED preserves variants and deduplicates
	pDrop := baseSnap("app:2", "org/app", "2")
	pDrop.TargetPlatform = PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"}
	pDrop.PlatformSupported = false
	pDrop.AvailablePlatforms = []PlatformSpec{
		{OS: "linux", Arch: "arm", Variant: "v6"},
		{OS: "linux", Arch: "arm", Variant: "v7"},
		{OS: "linux", Arch: "arm", Variant: "v7"},
	}
	fDrop := Evaluate(cosOld, pDrop, &ServiceSpec{Name: "app"})
	if len(fDrop) != 1 || !strings.Contains(fDrop[0].Evidence[0], "linux/arm/v6, linux/arm/v7") {
		t.Fatalf("expected deduplicated variants in PLATFORM_DROPPED evidence, got %+v", fDrop)
	}

	// 10. NF1: Sibling VOLUME move /data/db -> /data/store under mount /data MUST NOT be suppressed!
	sibVolOld := baseSnap("app:1", "org/app", "1")
	sibVolOld.Volumes["/data/db"] = true
	sibVolNew := baseSnap("app:2", "org/app", "2")
	sibVolNew.Volumes["/data/store"] = true
	fSibVol := Evaluate(sibVolOld, sibVolNew, &ServiceSpec{
		Name:   "app",
		Mounts: []MountSpec{{Target: "/data", Type: "volume"}},
	})
	if !hasRule(fSibVol, "VOLUME_PATH_CHANGED", SeverityHigh) {
		t.Fatalf("NF1: /data/db -> /data/store under mount /data must emit HIGH VOLUME_PATH_CHANGED, got %+v", fSibVol)
	}

	// 11. NF2: Non-stateful app same-mount path-like ENV change stays HIGH even on major bump
	nsOld := baseSnap("myapp:1", "org/myapp", "1")
	nsOld.Env["APP_DATA_DIR"] = "/data/v1"
	nsNew := baseSnap("myapp:2", "org/myapp", "2")
	nsNew.Env["APP_DATA_DIR"] = "/data/v2"
	fNS := Evaluate(nsOld, nsNew, &ServiceSpec{
		Name:   "app",
		Mounts: []MountSpec{{Target: "/data", Type: "volume"}},
	})
	if !hasRule(fNS, "ENV_DEFAULT_CHANGED", SeverityHigh) {
		t.Fatalf("NF2: non-stateful app same-mount ENV shift must remain HIGH, got %+v", fNS)
	}

	// 12. NF4: KEY=VALUE and shell-string commands match changed path env
	shOld := baseSnap("jdk:17", "org/jdk", "17")
	shOld.Env["JAVA_HOME"] = "/opt/java/17"
	shNew := baseSnap("jdk:21", "org/jdk", "21")
	shNew.Env["JAVA_HOME"] = "/opt/java/21"
	if !hasRule(Evaluate(shOld, shNew, &ServiceSpec{
		Name:               "app",
		HasExplicitCommand: true,
		CommandArgs:        []string{"sh", "-c", "JAVA_HOME=/opt/java/17 /opt/java/17/bin/java -jar app.jar"},
	}), "ENV_DEFAULT_CHANGED", SeverityHigh) {
		t.Fatal("NF4: expected HIGH ENV_DEFAULT_CHANGED for shell-string command referencing /opt/java/17")
	}

	// 13. PGDATA-pin: pinning PGDATA in environment: on old /var/lib/postgresql/data mount downgrades VOLUME_PATH_CHANGED to INFO
	pinnedSpec := &ServiceSpec{
		Name:             "db",
		ComposeFile:      "compose.yaml",
		Mounts:           []MountSpec{{Target: "/var/lib/postgresql/data", Type: "volume"}},
		ContainerEnvKeys: map[string]bool{"PGDATA": true},
	}
	fPinned := Evaluate(pg17, pg18, pinnedSpec)
	if hasRule(fPinned, "VOLUME_PATH_CHANGED", SeverityHigh) || hasRule(fPinned, "VOLUME_PATH_CHANGED", SeverityMedium) {
		t.Fatalf("expected PGDATA-pinned Postgres 17->18 to downgrade VOLUME_PATH_CHANGED to INFO, got %+v", fPinned)
	}
	if !hasRule(fPinned, "VOLUME_PATH_CHANGED", SeverityInfo) {
		t.Fatalf("expected INFO VOLUME_PATH_CHANGED for PGDATA-pinned upgrade, got %+v", fPinned)
	}
}

func TestAuditHardeningRegressions(t *testing.T) {
	// 1. Build-marker env ignore list suppresses systematic FPs while keeping DATABASE_URL / REDIS_URL
	for _, k := range []string{
		"REDIS_DOWNLOAD_SHA", "MYSQL_MAJOR", "MONGO_MAJOR", "DOCKER_PG_LLVM_DEPS",
		"IMMICH_BUILD", "IMMICH_BUILD_IMAGE", "IMMICH_BUILD_IMAGE_URL",
		"IMMICH_SOURCE_COMMIT", "IMMICH_SOURCE_REF", "IMMICH_SOURCE_URL",
		"SOURCE_COMMIT", "SOURCE_REF",
	} {
		if !isIgnoredEnvKey(k) {
			t.Fatalf("expected build-marker env %q to be ignored", k)
		}
	}
	if isIgnoredEnvKey("DATABASE_URL") || isIgnoredEnvKey("REDIS_URL") {
		t.Fatal("DATABASE_URL / REDIS_URL must NOT be ignored")
	}

	// 2. Overlapping-mount order independence (most-specific mount wins)
	mountsA := []MountSpec{{Target: "/var/lib/postgresql", Type: "volume"}, {Target: "/var/lib/postgresql/data", Type: "bind"}}
	mountsB := []MountSpec{{Target: "/var/lib/postgresql/data", Type: "bind"}, {Target: "/var/lib/postgresql", Type: "volume"}}
	mA, okA := matchingMount("/var/lib/postgresql/data/pg", mountsA)
	mB, okB := matchingMount("/var/lib/postgresql/data/pg", mountsB)
	if !okA || !okB || mA.Target != "/var/lib/postgresql/data" || mB.Target != "/var/lib/postgresql/data" {
		t.Fatalf("expected most-specific mount /var/lib/postgresql/data regardless of order, got A=%+v B=%+v", mA, mB)
	}

	// 3. Redis VOLUME downgrade gate: stays INFO when unrelated volume added; stays HIGH if WORKDIR != removed volume
	rOld := baseSnap("redis:7", "library/redis", "7")
	rOld.Volumes["/data"] = true
	rOld.WorkingDir = "/data"
	rNew := baseSnap("redis:8", "library/redis", "8")
	rNew.Volumes["/tmp-extra"] = true // unrelated added volume
	rNew.WorkingDir = "/data/"        // trailing slash normalized
	fRedis := Evaluate(rOld, rNew, &ServiceSpec{
		Name:   "cache",
		Mounts: []MountSpec{{Target: "/data", Type: "volume"}},
	})
	if !hasRule(fRedis, "VOLUME_PATH_CHANGED", SeverityInfo) || hasRule(fRedis, "VOLUME_PATH_CHANGED", SeverityHigh) {
		t.Fatalf("expected INFO (not HIGH) for removed /data when WORKDIR=/data/ even with unrelated added volume, got %+v", fRedis)
	}
	// If mount is "/" and WORKDIR is "/app" (not removed volume "/var/lib/data"), must remain HIGH
	wOld := baseSnap("app:1", "org/app", "1")
	wOld.Volumes["/var/lib/data"] = true
	wNew := baseSnap("app:2", "org/app", "2")
	wNew.WorkingDir = "/app"
	fWrongWD := Evaluate(wOld, wNew, &ServiceSpec{
		Name:   "app",
		Mounts: []MountSpec{{Target: "/", Type: "volume"}},
	})
	if !hasRule(fWrongWD, "VOLUME_PATH_CHANGED", SeverityHigh) {
		t.Fatalf("expected HIGH when WORKDIR /app != removed volume /var/lib/data under mount /, got %+v", fWrongWD)
	}

	// 4. Ephemeral (no-mount) stateful DB major bump emits INFO, not HIGH
	vOld := baseSnap("valkey:8", "library/valkey", "8")
	vNew := baseSnap("valkey:9", "library/valkey", "9")
	fEph := Evaluate(vOld, vNew, &ServiceSpec{Name: "cache"})
	if !hasRule(fEph, "MAJOR_VERSION_BUMP", SeverityInfo) || hasRule(fEph, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected INFO (not HIGH) for unmounted ephemeral valkey 8->9, got %+v", fEph)
	}

	// 5. Floating tag stateful DB major bump (mariadb:lts -> mariadb:12.0) detected via MARIADB_VERSION env
	mOld := baseSnap("mariadb:lts", "library/mariadb", "lts")
	mOld.Env["MARIADB_VERSION"] = "1:11.4.5+maria~ubu2404"
	mNew := baseSnap("mariadb:12.0", "library/mariadb", "12.0")
	mNew.Env["MARIADB_VERSION"] = "1:12.0.1+maria~ubu2404"
	fMaria := Evaluate(mOld, mNew, &ServiceSpec{
		Name:   "db",
		Mounts: []MountSpec{{Target: "/var/lib/mysql", Type: "volume"}},
	})
	if !hasRule(fMaria, "MAJOR_VERSION_BUMP", SeverityHigh) {
		t.Fatalf("expected HIGH MAJOR_VERSION_BUMP for mounted mariadb:lts (11.x) -> 12.0, got %+v", fMaria)
	}

	// 6. Fast-path equal digest still emits UNPINNED_TAG for :latest
	latA := baseSnap("nginx:latest", "library/nginx", "latest")
	latA.HasExplicitTag = true
	latB := baseSnap("nginx:latest", "library/nginx", "latest")
	latB.HasExplicitTag = true
	fLat := Evaluate(latA, latB, &ServiceSpec{Name: "web"})
	if !hasRule(fLat, "UNPINNED_TAG", SeverityInfo) {
		t.Fatalf("expected UNPINNED_TAG on equal-digest :latest, got %+v", fLat)
	}

	// 7. Cross-registry repo change emits IMAGE_REPO_CHANGED
	regA := baseSnap("docker.io/library/redis:7", "library/redis", "7")
	regA.Registry = "index.docker.io"
	regB := baseSnap("ghcr.io/library/redis:7", "library/redis", "7")
	regB.Registry = "ghcr.io"
	regB.IndexDigest = "sha256:other-i"
	regB.ManifestDigest = "sha256:other-m"
	fReg := Evaluate(regA, regB, &ServiceSpec{Name: "cache"})
	if !hasRule(fReg, "IMAGE_REPO_CHANGED", SeverityMedium) {
		t.Fatalf("expected IMAGE_REPO_CHANGED on cross-registry move, got %+v", fReg)
	}

	// 8. Multi-part CalVer (24.04.1), normWorkdir trailing slash, normUser("0:root"), normSignal, shell metachars
	if _, ok := parseStrictMajorForRepo("library/ubuntu", "24.04.1"); ok {
		t.Fatal("expected 24.04.1 to be rejected as multi-part CalVer")
	}
	if normWorkdir("/app/") != "/app" {
		t.Fatalf("normWorkdir(\"/app/\") = %q, want \"/app\"", normWorkdir("/app/"))
	}
	if normUser("0:root") != "0" || normUser("root:0") != "0" {
		t.Fatalf("expected 0:root and root:0 to normalize to 0")
	}
	if normSignal("6") != "SIGABRT" || normSignal("28") != "SIGWINCH" || normSignal("13") != "SIGPIPE" {
		t.Fatalf("expected expanded signal table normalization")
	}
	if !commandReferencesPath([]string{"sh", "-c", "echo hi;PATH=/opt/java/17/bin:$PATH|cat"}, "/opt/java/17") {
		t.Fatal("expected commandReferencesPath to match ;, |, and PATH=...:$PATH forms")
	}
	if !commandReferencesPath([]string{"sh", "-c", "echo $(/opt/java/17/bin/java -version)"}, "/opt/java/17") {
		t.Fatal("expected commandReferencesPath to match $(...) form")
	}
	if !commandHasRelativePath([]string{"sh", "-c", "echo ok;./start.sh|tee log"}) {
		t.Fatal("expected commandHasRelativePath to match ; and | shell forms")
	}
}
