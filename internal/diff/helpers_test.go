package diff

import "testing"

func TestIsWithinMountBoundaryAndPOSIX(t *testing.T) {
	if !isWithinMount("/var/lib/postgresql/data", "/var/lib/postgresql/data") {
		t.Fatal("exact path should match")
	}
	if !isWithinMount("/var/lib/postgresql/data/", "/var/lib/postgresql/data") {
		t.Fatal("exact path with trailing slash should match")
	}
	if !isWithinMount("/var/lib/postgresql/18/docker", "/var/lib/postgresql") {
		t.Fatal("subpath should match parent mount")
	}
	if isWithinMount("/var/lib/postgresql-backup", "/var/lib/postgresql") {
		t.Fatal("sibling prefix /var/lib/postgresql-backup MUST NOT match /var/lib/postgresql")
	}
	if !isWithinMount("/anything/here", "/") {
		t.Fatal("root mount / must match all paths")
	}
	if isWithinMount("", "/data") || isWithinMount("/data", "") {
		t.Fatal("empty path or mount must return false")
	}
}

func TestEnvIgnoreListNarrowing(t *testing.T) {
	for _, ignored := range []string{
		"PATH", "GPG_KEYS", "GOSU_VERSION", "PG_MAJOR", "DEBIAN_FRONTEND",
		"LANG", "TZ", "LC_ALL", "BUILD_DATE", "PG_VERSION",
		"APP_SHA256", "APP_SHA512", "RUBY_DOWNLOAD_URL",
	} {
		if !isIgnoredEnvKey(ignored) {
			t.Fatalf("expected %s to be ignored", ignored)
		}
	}
	for _, kept := range []string{"DATABASE_URL", "REDIS_URL", "PGDATA", "JAVA_HOME", "PYTHONHOME"} {
		if isIgnoredEnvKey(kept) {
			t.Fatalf("expected %s NOT to be ignored", kept)
		}
	}
}

func TestSemverAndCalVerAndStatefulRepo(t *testing.T) {
	maj17, ok17 := parseStrictMajor("17.2-alpine3.20")
	maj18, ok18 := parseStrictMajor("v18-bookworm")
	if !ok17 || !ok18 || maj17 != 17 || maj18 != 18 {
		t.Fatalf("expected 17 and 18, got (%d,%v) (%d,%v)", maj17, ok17, maj18, ok18)
	}
	for _, nonSemver := range []string{"2026.01.1", "1999.1", "20260101", "24.04", "latest", ""} {
		if _, ok := parseStrictMajor(nonSemver); ok {
			t.Fatalf("expected %q to be skipped by strict semver major parser", nonSemver)
		}
	}
	// NF5: 17.10 and 20.10 must parse as SemVer majors on non-CalVer repos; ubuntu:24.10 is CalVer
	if m, ok := parseStrictMajorForRepo("library/postgres", "17.10"); !ok || m != 17 {
		t.Fatalf("expected postgres:17.10 to parse as major 17, got (%d,%v)", m, ok)
	}
	if m, ok := parseStrictMajorForRepo("library/node", "20.10"); !ok || m != 20 {
		t.Fatalf("expected node:20.10 to parse as major 20, got (%d,%v)", m, ok)
	}
	if _, ok := parseStrictMajorForRepo("library/ubuntu", "24.10"); ok {
		t.Fatal("expected ubuntu:24.10 to be skipped as YY.MM CalVer")
	}
	if !isStatefulDatabaseRepo("library/postgres") || !isStatefulDatabaseRepo("bitnami/valkey") {
		t.Fatal("expected postgres and valkey to match stateful DB allowlist")
	}
	if isStatefulDatabaseRepo("library/nginx") {
		t.Fatal("nginx should not be in stateful DB allowlist")
	}
}

func TestCommandHasRelativePath(t *testing.T) {
	if !commandHasRelativePath([]string{"--config", "./conf/app.yml"}) {
		t.Fatal("expected ./conf/app.yml to be detected as relative path")
	}
	if !commandHasRelativePath([]string{"../run.sh"}) {
		t.Fatal("expected ../run.sh to be detected as relative path")
	}
	if !commandHasRelativePath([]string{"scripts/start.sh"}) {
		t.Fatal("expected scripts/start.sh to be detected as relative path")
	}
	if commandHasRelativePath([]string{"--url", "https://example.com/a/b", "/usr/local/bin/app", "-flag/ignored", "serve"}) {
		t.Fatal("flags, URLs, absolute paths, and bare subcommands must not count as relative paths")
	}
}
