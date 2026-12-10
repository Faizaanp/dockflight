package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSpecsSecretHygieneAndDotEnvSeparation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OS_ENV_ONLY_SECRET", "os-secret-value-777")

	// Project .env has PG_TAG (interpolation), PORT_EXT (port interpolation), and DOTENV_ONLY_SECRET (must NOT enter ContainerEnvKeys or leak!)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("PG_TAG=17\nPORT_EXT=5432\nDOTENV_ONLY_SECRET=super-secret-value-999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("ENVFILE_KEY=top-secret-token-abc\nexport EXPORTED_KEY=another-secret-xyz\nBARE_ENVFILE_KEY\n# comment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	composeYAML := `
services:
  db:
    image: postgres:${PG_TAG:-16}
    environment:
      POSTGRES_PASSWORD: ultra-secret-db-password
      BARE_ENVIRONMENT_KEY:
    env_file:
      - app.env
      - missing.env
    volumes:
      - pgdata:/var/lib/postgresql/data/
    ports:
      - "${PORT_EXT}:5432"
      - "5353:5353/udp"
    command: ["./entrypoint.sh", "--token=${DOTENV_ONLY_SECRET}", "--os=${OS_ENV_ONLY_SECRET}"]
  api:
    image: myapi:1.0
    depends_on:
      db:
        condition: service_healthy
  worker:
    image: myworker:1.0
    depends_on:
      db:
        condition: service_healthy
  logger:
    image: mylogger:1.0
    depends_on:
      db:
        condition: service_started
  builder_only:
    build: .
volumes:
  pgdata:
`

	cPath := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cPath, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	specs, displayPath, err := LoadSpecs(context.Background(), LoadOptions{
		Files:      []string{cPath},
		WorkingDir: dir,
		Stderr:     &stderr,
	})
	if err != nil {
		t.Fatalf("LoadSpecs failed: %v", err)
	}
	if displayPath != "compose.yaml" {
		t.Fatalf("expected displayPath compose.yaml, got %q", displayPath)
	}
	if !strings.Contains(stderr.String(), "note:") || !strings.Contains(stderr.String(), "missing.env") {
		t.Fatalf("expected stderr note about missing.env, got %q", stderr.String())
	}
	if _, exists := specs["builder_only"]; exists {
		t.Fatalf("build-only service without image: must be skipped")
	}
	db := specs["db"]
	if db == nil {
		t.Fatalf("expected db service in specs")
	}
	if db.Image != "postgres:17" {
		t.Fatalf("expected interpolated image postgres:17, got %q", db.Image)
	}
	if len(db.Mounts) != 1 || db.Mounts[0].Target != "/var/lib/postgresql/data" || db.Mounts[0].Type != "volume" {
		t.Fatalf("unexpected mounts: %+v", db.Mounts)
	}
	if !db.MappedContainerPorts["5432/tcp"] || !db.MappedContainerPorts["5353/udp"] {
		t.Fatalf("unexpected MappedContainerPorts: %v", db.MappedContainerPorts)
	}
	for _, k := range []string{"POSTGRES_PASSWORD", "BARE_ENVIRONMENT_KEY", "ENVFILE_KEY", "EXPORTED_KEY", "BARE_ENVFILE_KEY"} {
		if !db.ContainerEnvKeys[k] {
			t.Fatalf("expected %s in ContainerEnvKeys: %v", k, db.ContainerEnvKeys)
		}
	}
	for _, k := range []string{"DOTENV_ONLY_SECRET", "PG_TAG", "PORT_EXT", "OS_ENV_ONLY_SECRET"} {
		if db.ContainerEnvKeys[k] {
			t.Fatalf("project .env / OS env key %s must NOT populate ContainerEnvKeys: %v", k, db.ContainerEnvKeys)
		}
	}
	if !db.HasExplicitCommand {
		t.Fatalf("expected HasExplicitCommand=true")
	}
	wantCmd := []string{"./entrypoint.sh", "--token=${DOTENV_ONLY_SECRET}", "--os=${OS_ENV_ONLY_SECRET}"}
	if len(db.CommandArgs) != len(wantCmd) {
		t.Fatalf("CommandArgs = %v, want %v", db.CommandArgs, wantCmd)
	}
	for i := range wantCmd {
		if db.CommandArgs[i] != wantCmd[i] {
			t.Fatalf("CommandArgs[%d] = %q, want %q", i, db.CommandArgs[i], wantCmd[i])
		}
	}
	if len(db.HealthDependents) != 2 || db.HealthDependents[0] != "api" || db.HealthDependents[1] != "worker" {
		t.Fatalf("expected sorted HealthDependents=[api worker], got %v", db.HealthDependents)
	}

	// Secret-leak check across serialized struct
	rawJSON, err := json.Marshal(specs)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"super-secret-value-999", "top-secret-token-abc", "another-secret-xyz", "ultra-secret-db-password", "os-secret-value-777"} {
		if strings.Contains(string(rawJSON), secret) {
			t.Fatalf("SECURITY VIOLATION: secret value %q leaked into ServiceSpec JSON!", secret)
		}
	}
}

func TestMissingExplicitEnvFileEmitsNoteAndContinues(t *testing.T) {
	dir := t.TempDir()
	cPath := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cPath, []byte("services:\n  app:\n    image: alpine:3.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	specs, _, err := LoadSpecs(context.Background(), LoadOptions{
		Files:      []string{cPath},
		EnvFile:    filepath.Join(dir, "nonexistent.env"),
		WorkingDir: dir,
		Stderr:     &stderr,
	})
	if err != nil {
		t.Fatalf("expected LoadSpecs to continue on missing --env-file, got: %v", err)
	}
	if specs["app"] == nil || specs["app"].Image != "alpine:3.20" {
		t.Fatalf("unexpected specs: %+v", specs)
	}
	if !strings.Contains(stderr.String(), "note:") || !strings.Contains(stderr.String(), "nonexistent.env") {
		t.Fatalf("expected stderr note for missing --env-file, got %q", stderr.String())
	}
}

func TestTargetShorthandAndBaseFileNewSpecResolution(t *testing.T) {
	dir := t.TempDir()
	oldYML := filepath.Join(dir, "old.yml")
	newYML := filepath.Join(dir, "new.yml")
	if err := os.WriteFile(oldYML, []byte("services:\n  db:\n    image: postgres:17\n    volumes:\n      - pgdata:/var/lib/postgresql/data\n  reg:\n    image: localhost:5000/org/app:1.0@sha256:abcdef0123456789\n  same:\n    image: alpine:3.20\nvolumes:\n  pgdata:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newYML, []byte("services:\n  db:\n    image: postgres:18\n    volumes:\n      - pgdata:/var/lib/postgresql\n  reg:\n    image: localhost:5000/org/app:1.0@sha256:abcdef0123456789\n  same:\n    image: alpine:3.20\n  brandnew:\n    image: redis:7\nvolumes:\n  pgdata:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pairs, _, err := ResolveBaseFilePairs(context.Background(), LoadOptions{Files: []string{oldYML}}, LoadOptions{Files: []string{newYML}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 1 || pairs[0].Service != "db" {
		t.Fatalf("expected only changed service db (skipping brandnew and unchanged), got %+v", pairs)
	}
	if pairs[0].OldRef != "postgres:17" || pairs[0].NewRef != "postgres:18" {
		t.Fatalf("unexpected refs: %+v", pairs[0])
	}
	if len(pairs[0].Spec.Mounts) != 1 || pairs[0].Spec.Mounts[0].Target != "/var/lib/postgresql" {
		t.Fatalf("expected NEW Compose mount /var/lib/postgresql, got %+v", pairs[0].Spec.Mounts)
	}

	// Shorthand --target db=:19 and registry+port+digest stripping
	specs, _, err := LoadSpecs(context.Background(), LoadOptions{Files: []string{oldYML}})
	if err != nil {
		t.Fatal(err)
	}
	tPairs, err := ResolveTargetFlagPairs(specs, []string{"db=:19", "reg=:2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tPairs) != 2 || tPairs[0].NewRef != "postgres:19" || tPairs[1].NewRef != "localhost:5000/org/app:2.0" {
		t.Fatalf("unexpected target pairs: %+v", tPairs)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestResolveGitBasePairsSubdirDotEnvAndBrandNewFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	runGit(t, repoDir, "config", "user.email", "test@example.com")
	runGit(t, repoDir, "config", "user.name", "Test User")

	subDir := filepath.Join(repoDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// sub/.env provides OLD_TAG for base commit interpolation and NEW_TAG for working tree;
	// ResolveGitBasePairs MUST pass sub/ as baseOpts.WorkingDir so sub/.env is found!
	if err := os.WriteFile(filepath.Join(subDir, ".env"), []byte("BASE_TAG=17\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subCompose := filepath.Join(subDir, "compose.yaml")
	if err := os.WriteFile(subCompose, []byte("services:\n  db:\n    image: postgres:${BASE_TAG}\n    volumes:\n      - pgdata:/var/lib/postgresql/data\nvolumes:\n  pgdata:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "initial")

	// Update sub/compose.yaml in working tree (and add a brandnew service)
	if err := os.WriteFile(subCompose, []byte("services:\n  db:\n    image: postgres:18\n    volumes:\n      - pgdata:/var/lib/postgresql\n  cache:\n    image: redis:7\nvolumes:\n  pgdata:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Test running with Files: [subCompose] and empty WorkingDir (WorkingDir inferred from file dir)
	pairs, displayPath, err := ResolveGitBasePairs(context.Background(), "HEAD", LoadOptions{
		Files: []string{subCompose},
	})
	if err != nil {
		t.Fatalf("ResolveGitBasePairs failed: %v", err)
	}
	if displayPath != "compose.yaml" {
		t.Fatalf("expected displayPath compose.yaml, got %q", displayPath)
	}
	if len(pairs) != 1 || pairs[0].Service != "db" {
		t.Fatalf("expected only changed service db, got %+v", pairs)
	}
	if pairs[0].OldRef != "postgres:17" || pairs[0].NewRef != "postgres:18" {
		t.Fatalf("expected OldRef=postgres:17 (interpolated from sub/.env!) and NewRef=postgres:18, got %+v", pairs[0])
	}
	if pairs[0].Spec.Mounts[0].Target != "/var/lib/postgresql" {
		t.Fatalf("expected NEW mount /var/lib/postgresql, got %+v", pairs[0].Spec.Mounts)
	}

	// Test brand-new Compose file not present in HEAD -> returns 0 pairs cleanly
	brandNewFile := filepath.Join(repoDir, "brandnew.yaml")
	if err := os.WriteFile(brandNewFile, []byte("services:\n  web:\n    image: nginx:1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bnPairs, bnPath, err := ResolveGitBasePairs(context.Background(), "HEAD", LoadOptions{
		Files: []string{brandNewFile},
	})
	if err != nil {
		t.Fatalf("expected brand-new Compose file to skip cleanly, got err: %v", err)
	}
	if bnPath != "brandnew.yaml" || len(bnPairs) != 0 {
		t.Fatalf("expected 0 pairs and brandnew.yaml, got pairs=%+v path=%q", bnPairs, bnPath)
	}

	// Test missing git ref with origin/ prefix -> strips origin/ in fetch hint
	_, _, err = ResolveGitBasePairs(context.Background(), "origin/nonexistent-branch", LoadOptions{
		Files: []string{subCompose},
	})
	if err == nil || !strings.Contains(err.Error(), "git fetch origin nonexistent-branch --depth=1") {
		t.Fatalf("expected stripped origin/ in shallow-clone hint, got: %v", err)
	}
	if strings.Contains(err.Error(), "origin origin/") {
		t.Fatalf("must not double origin prefix in hint: %v", err)
	}

	// Test missing git ref with upstream/ prefix -> uses `git fetch upstream <branch>`
	_, _, err = ResolveGitBasePairs(context.Background(), "upstream/nonexistent-branch", LoadOptions{
		Files: []string{subCompose},
	})
	if err == nil || !strings.Contains(err.Error(), "git fetch upstream nonexistent-branch --depth=1") {
		t.Fatalf("expected `git fetch upstream nonexistent-branch --depth=1` in hint, got: %v", err)
	}

	// Test all-zero SHA -> clear message
	_, _, err = ResolveGitBasePairs(context.Background(), "0000000000000000000000000000000000000000", LoadOptions{
		Files: []string{subCompose},
	})
	if err == nil || !strings.Contains(err.Error(), "all-zero SHA") {
		t.Fatalf("expected all-zero SHA error, got: %v", err)
	}
}

func TestLoadSpecsMissingDotEnvVolumeFallbackAndEnvKeyValidation(t *testing.T) {
	dir := t.TempDir()
	// Immich-style Compose file with unset ${UPLOAD_LOCATION} and ${DB_DATA_LOCATION} and missing .env
	composeYML := `services:
  immich:
    image: ghcr.io/immich-app/immich-server:${IMMICH_VERSION:-release}
    volumes:
      - ${UPLOAD_LOCATION}:/usr/src/app/upload
    env_file:
      - bad.env
  database:
    image: postgres:17
    volumes:
      - ${DB_DATA_LOCATION}:/var/lib/postgresql/data
`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeYML), 0o644); err != nil {
		t.Fatal(err)
	}
	// bad.env contains a valid key, an export key, and a bogus shell command line
	if err := os.WriteFile(filepath.Join(dir, "bad.env"), []byte("VALID_KEY=secret\nexport EXPORTED_KEY=1\necho \"not a key\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	specs, _, err := LoadSpecs(context.Background(), LoadOptions{
		WorkingDir: dir,
		Stderr:     &stderr,
	})
	if err != nil {
		t.Fatalf("expected missing .env fallback to succeed, got error: %v", err)
	}
	if !strings.Contains(stderr.String(), "note: .env not found; substituted placeholder host paths") {
		t.Fatalf("expected note on stderr, got: %q", stderr.String())
	}
	dbSpec := specs["database"]
	if dbSpec == nil || len(dbSpec.Mounts) != 1 || dbSpec.Mounts[0].Target != "/var/lib/postgresql/data" {
		t.Fatalf("expected preserved mount target /var/lib/postgresql/data, got %+v", dbSpec)
	}
	immSpec := specs["immich"]
	if immSpec == nil || immSpec.Image != "ghcr.io/immich-app/immich-server:release" {
		t.Fatalf("expected default image tag release preserved, got %+v", immSpec)
	}
	if !immSpec.ContainerEnvKeys["VALID_KEY"] || !immSpec.ContainerEnvKeys["EXPORTED_KEY"] {
		t.Fatalf("expected valid keys in ContainerEnvKeys, got %+v", immSpec.ContainerEnvKeys)
	}
	for k := range immSpec.ContainerEnvKeys {
		if strings.Contains(k, "echo") {
			t.Fatalf("invalid shell line must not be added to ContainerEnvKeys: %q", k)
		}
	}

	// Partial .env (defines IMMICH_VERSION=v1.120 but omits UPLOAD_LOCATION / DB_DATA_LOCATION)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("IMMICH_VERSION=v1.120\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	partialSpecs, _, err := LoadSpecs(context.Background(), LoadOptions{
		WorkingDir: dir,
		Stderr:     &stderr,
	})
	if err != nil {
		t.Fatalf("expected partial .env fallback to succeed, got error: %v", err)
	}
	if partialSpecs["immich"] == nil || partialSpecs["immich"].Image != "ghcr.io/immich-app/immich-server:v1.120" {
		t.Fatalf("expected partial .env IMMICH_VERSION=v1.120 preserved, got %+v", partialSpecs["immich"])
	}
	if !strings.Contains(stderr.String(), "missing from .env") {
		t.Fatalf("expected partial .env placeholder note on stderr, got: %q", stderr.String())
	}

	// Verify duplicate --target deduplication
	pairs, err := ResolveTargetFlagPairs(specs, []string{"database=:18", "database=postgres:18"})
	if err != nil {
		t.Fatalf("ResolveTargetFlagPairs failed: %v", err)
	}
	if len(pairs) != 1 {
		t.Fatalf("expected duplicate --target deduplicated to 1 pair, got %+v", pairs)
	}
}

func TestEnvFileDottedDashedKeysDefaultNonShadowAndRequiredVarHint(t *testing.T) {
	dir := t.TempDir()
	// Dotted and dashed keys in env_file must be preserved
	if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("MY.DOT=1\nMY-DASH=2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	yml := `services:
  app:
    image: app:1
    env_file:
      - app.env
    volumes:
      - ${DATA_DIR:-./default-data}:/data
`
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	specs, _, err := LoadSpecs(context.Background(), LoadOptions{WorkingDir: dir})
	if err != nil {
		t.Fatalf("LoadSpecs failed: %v", err)
	}
	if !specs["app"].ContainerEnvKeys["MY.DOT"] || !specs["app"].ContainerEnvKeys["MY-DASH"] {
		t.Fatalf("expected MY.DOT and MY-DASH in ContainerEnvKeys, got %+v", specs["app"].ContainerEnvKeys)
	}
	// :-default must NOT be collected as an unset volume source var
	unset := collectUnsetVolumeSourceVars(map[string]any{
		"services": map[string]any{
			"app": map[string]any{
				"volumes": []any{"${DATA_DIR:-./default-data}:/data", "${OTHER_DIR-./other}:/other", "${MUST_SET}:/req"},
			},
		},
	}, map[string]bool{})
	if len(unset) != 1 || unset[0] != "MUST_SET" {
		t.Fatalf("expected only MUST_SET as unset var (not :-default vars), got %v", unset)
	}

	// Required :? variable without .env must include create .env hint
	reqDir := t.TempDir()
	reqYml := `services:
  db:
    image: postgres:17
    environment:
      POSTGRES_PASSWORD: ${PG_PASS:?database password required}
`
	if err := os.WriteFile(filepath.Join(reqDir, "compose.yaml"), []byte(reqYml), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, reqErr := LoadSpecs(context.Background(), LoadOptions{WorkingDir: reqDir})
	if reqErr == nil || !strings.Contains(reqErr.Error(), "create a .env file") {
		t.Fatalf("expected create .env hint for missing :? var, got: %v", reqErr)
	}

	// feature/foo git-hint must NOT suggest `git fetch feature foo`
	gitDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(gitDir, "compose.yaml"), []byte("services:\n  db:\n    image: postgres:17\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", gitDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "t@example.com")
	runGit("config", "user.name", "T")
	runGit("add", "compose.yaml")
	runGit("commit", "-m", "init")
	_, _, gitErr := ResolveGitBasePairs(context.Background(), "feature/foo", LoadOptions{WorkingDir: gitDir})
	if gitErr == nil || strings.Contains(gitErr.Error(), "git fetch feature foo") || !strings.Contains(gitErr.Error(), "git fetch origin feature/foo") {
		t.Fatalf("expected `git fetch origin feature/foo` hint, got: %v", gitErr)
	}
}
