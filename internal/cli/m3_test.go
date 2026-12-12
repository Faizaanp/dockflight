package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/daemon"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/lock"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"net/http/httptest"
)

func TestM3AcceptanceCompiledBinaryVersionLockAndBareCheck(t *testing.T) {
	binName := "dockflight"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)

	buildCmd := exec.Command("go", "build", "-ldflags", "-X main.version=v0.3.0", "-o", binPath, "../../cmd/dockflight")
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build with version ldflags failed: %v\n%s", err, string(buildOut))
	}

	// 1. --version outputs v0.3.0
	var verOut, verErr bytes.Buffer
	verCmd := exec.Command(binPath, "--version")
	verCmd.Stdout = &verOut
	verCmd.Stderr = &verErr
	if err := verCmd.Run(); err != nil {
		t.Fatalf("dockflight --version failed: %v\nstderr=%s", err, verErr.String())
	}
	if !strings.Contains(verOut.String(), "v0.3.0") {
		t.Fatalf("expected --version to contain v0.3.0, got %q", verOut.String())
	}

	// 2. Compiled `dockflight lock` + bare `dockflight check` against local pkg/registry
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	svcRef := pushImg(t, host, "testorg/customapp:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			User:         "1000:1000",
			Env:          []string{"APP_DATA=/data"},
			Volumes:      map[string]struct{}{"/data": {}},
			Entrypoint:   []string{"/entrypoint.sh"},
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  app:\n" +
		"    image: " + svcRef + "\n" +
		"    command: [\"--serve\"]\n" +
		"    ports:\n" +
		"      - \"8080:8080\"\n" +
		"    volumes:\n" +
		"      - appdata:/data\n" +
		"volumes:\n" +
		"  appdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2a. `dockflight lock -f <compose>` creates dockflight.lock alongside <compose>
	var lockOut, lockErr bytes.Buffer
	lockCmd := exec.Command(binPath, "lock", "-f", cFile, "--platform", "linux/amd64", "--no-cache")
	lockCmd.Stdout = &lockOut
	lockCmd.Stderr = &lockErr
	if err := lockCmd.Run(); err != nil {
		t.Fatalf("compiled `dockflight lock` failed: %v\nout=%s\nstderr=%s", err, lockOut.String(), lockErr.String())
	}

	lockPath := filepath.Join(dir, lock.DefaultFileName)
	lf, err := lock.Read(lockPath)
	if err != nil {
		t.Fatalf("expected dockflight.lock alongside compose file at %s: %v", lockPath, err)
	}
	if lf.Version != lock.CurrentVersion || lf.Platform != "linux/amd64" {
		t.Fatalf("unexpected lockfile header: %+v", lf)
	}
	lockedApp, ok := lf.Services["app"]
	if !ok || !strings.HasPrefix(lockedApp.IndexDigest, "sha256:") || !strings.HasPrefix(lockedApp.ManifestDigest, "sha256:") {
		t.Fatalf("unexpected locked service entry: %+v", lf.Services)
	}

	// 2b. Identical digest -> bare `dockflight check` returns exit 0
	var check0Out, check0Err bytes.Buffer
	check0Cmd := exec.Command(binPath, "check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json")
	check0Cmd.Stdout = &check0Out
	check0Cmd.Stderr = &check0Err
	if err := check0Cmd.Run(); err != nil {
		t.Fatalf("expected identical digest bare check exit 0, got err=%v\nout=%s\nstderr=%s", err, check0Out.String(), check0Err.String())
	}
	var rep0 diff.Report
	if err := json.Unmarshal(check0Out.Bytes(), &rep0); err != nil {
		t.Fatalf("invalid JSON on identical digest check: %v\n%s", err, check0Out.String())
	}
	if rep0.ExitCode != 0 || rep0.Footer != diff.MandatoryFooter {
		t.Fatalf("unexpected exit-0 report metadata: %+v", rep0)
	}

	// 2c. Mutate :latest with HIGH breaking change (ENTRYPOINT_CHANGED) -> bare `dockflight check` exits 1
	pushImg(t, host, "testorg/customapp:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			User:         "1000:1000",
			Env:          []string{"APP_DATA=/data"},
			Volumes:      map[string]struct{}{"/data": {}},
			Entrypoint:   []string{"/usr/local/bin/new-entrypoint.sh"},
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})

	var check1Out, check1Err bytes.Buffer
	check1Cmd := exec.Command(binPath, "check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json")
	check1Cmd.Stdout = &check1Out
	check1Cmd.Stderr = &check1Err
	err = check1Cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		t.Fatalf("expected exit 1 on HIGH :latest contract break, got err=%v out=%s stderr=%s", err, check1Out.String(), check1Err.String())
	}
	if !strings.Contains(check1Out.String(), "ENTRYPOINT_CHANGED") {
		t.Fatalf("expected ENTRYPOINT_CHANGED in bare check output:\n%s", check1Out.String())
	}

	// 2d. Mutate :latest with CRITICAL breaking change (DATA_PATH_OUTSIDE_MOUNT) -> bare `dockflight check` exits 2
	pushImg(t, host, "testorg/customapp:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			User:         "1000:1000",
			Env:          []string{"APP_DATA=/var/lib/new-data"},
			Volumes:      map[string]struct{}{"/var/lib/new-data": {}},
			Entrypoint:   []string{"/entrypoint.sh"},
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})

	var check2Out, check2Err bytes.Buffer
	check2Cmd := exec.Command(binPath, "check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json")
	check2Cmd.Stdout = &check2Out
	check2Cmd.Stderr = &check2Err
	err = check2Cmd.Run()
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("expected exit 2 on CRITICAL :latest contract break, got err=%v out=%s stderr=%s", err, check2Out.String(), check2Err.String())
	}
	if !strings.Contains(check2Out.String(), "DATA_PATH_OUTSIDE_MOUNT") {
		t.Fatalf("expected DATA_PATH_OUTSIDE_MOUNT in bare check output:\n%s", check2Out.String())
	}
}

func TestM3AcceptanceLockEdgeCases(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	webRef := pushImg(t, host, "org/web:1.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	apiRef := pushImg(t, host, "org/api:1.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	armOnlyRef := pushImg(t, host, "org/armonly:1.0", v1.ConfigFile{OS: "linux", Architecture: "arm64", Variant: "v8"})

	// 1. Skips build:-only services and writes deterministic sorted lockfile
	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  web:\n" +
		"    image: " + webRef + "\n" +
		"  api:\n" +
		"    image: " + apiRef + "\n" +
		"  localbuild:\n" +
		"    build: .\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var out1, err1 bytes.Buffer
	if code := Run([]string{"lock", "-f", cFile, "--platform", "linux/amd64", "--no-cache"}, &out1, &err1); code != 0 {
		t.Fatalf("dockflight lock failed: code=%d out=%s err=%s", code, out1.String(), err1.String())
	}
	lockPath := filepath.Join(dir, lock.DefaultFileName)
	raw1, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lockfile: %v", err)
	}
	if !bytes.HasSuffix(raw1, []byte("\n")) {
		t.Fatalf("expected trailing newline in lockfile")
	}

	lf, err := lock.Read(lockPath)
	if err != nil {
		t.Fatalf("lock.Read failed: %v", err)
	}
	if _, hasBuild := lf.Services["localbuild"]; hasBuild {
		t.Fatalf("expected build:-only service skipped from lockfile, got %+v", lf.Services)
	}
	if len(lf.Services) != 2 {
		t.Fatalf("expected 2 locked services (api, web), got %+v", lf.Services)
	}

	// Re-running lock produces byte-for-byte identical output
	var out2, err2 bytes.Buffer
	if code := Run([]string{"lock", "-f", cFile, "--platform", "linux/amd64", "--no-cache"}, &out2, &err2); code != 0 {
		t.Fatalf("second dockflight lock failed: code=%d err=%s", code, err2.String())
	}
	raw2, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("expected deterministic identical lockfile bytes across runs:\nrun1:\n%s\nrun2:\n%s", string(raw1), string(raw2))
	}

	// 2. Unsupported platform fails exit 3 and does not write lockfile
	armDir := t.TempDir()
	armCompose := filepath.Join(armDir, "compose.yaml")
	if err := os.WriteFile(armCompose, []byte("services:\n  arm:\n    image: "+armOnlyRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var outArm, errArm bytes.Buffer
	codeArm := Run([]string{"lock", "-f", armCompose, "--platform", "linux/amd64", "--no-cache"}, &outArm, &errArm)
	if codeArm != 3 || !strings.Contains(errArm.String(), "not supported by image") {
		t.Fatalf("expected exit 3 unsupported platform, got code=%d stderr=%q", codeArm, errArm.String())
	}
	if _, statErr := os.Stat(filepath.Join(armDir, lock.DefaultFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no lockfile created when lock fails on unsupported platform")
	}

	// 3. Registry 404 fails exit 3 and does not write lockfile
	missingDir := t.TempDir()
	missingCompose := filepath.Join(missingDir, "compose.yaml")
	missingRef := host + "/org/doesnotexist:1.0"
	if err := os.WriteFile(missingCompose, []byte("services:\n  missing:\n    image: "+missingRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out404, err404 bytes.Buffer
	code404 := Run([]string{"lock", "-f", missingCompose, "--platform", "linux/amd64", "--no-cache"}, &out404, &err404)
	if code404 != 3 || !strings.Contains(err404.String(), "404") {
		t.Fatalf("expected exit 3 on 404 during lock, got code=%d stderr=%q", code404, err404.String())
	}
	if _, statErr := os.Stat(filepath.Join(missingDir, lock.DefaultFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no lockfile created when lock fails on 404")
	}

	// 4. Empty --lockfile rejected with exit 3
	var outEmpty, errEmpty bytes.Buffer
	codeEmpty := Run([]string{"lock", "-f", cFile, "--lockfile", "  "}, &outEmpty, &errEmpty)
	if codeEmpty != 3 || !strings.Contains(errEmpty.String(), "--lockfile cannot be empty") {
		t.Fatalf("expected exit 3 for blank --lockfile, got code=%d stderr=%q", codeEmpty, errEmpty.String())
	}
}

func TestM3AcceptanceBareCheckLockfileEdgeCases(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	svcARef := pushImg(t, host, "org/svc-a:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{ExposedPorts: map[string]struct{}{"80/tcp": {}}},
	})
	svcBRef := pushImg(t, host, "org/svc-b:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})
	svcCRef := pushImg(t, host, "org/svc-c:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	initialCompose := "services:\n" +
		"  svca:\n" +
		"    image: " + svcARef + "\n" +
		"    ports:\n" +
		"      - \"8080:80\"\n" +
		"  svcb:\n" +
		"    image: " + svcBRef + "\n"
	if err := os.WriteFile(cFile, []byte(initialCompose), 0o644); err != nil {
		t.Fatal(err)
	}

	customLock := filepath.Join(t.TempDir(), "nested", "custom.lock")
	var out, errBuf bytes.Buffer
	if code := Run([]string{"lock", "-f", cFile, "--lockfile", customLock, "--platform", "linux/amd64", "--no-cache"}, &out, &errBuf); code != 0 {
		t.Fatalf("lock with custom --lockfile failed: code=%d stderr=%q", code, errBuf.String())
	}

	// 1. Newly added service (svcc) skipped with stderr note; removed lockfile service (svcb) skipped cleanly
	updatedCompose := "services:\n" +
		"  svca:\n" +
		"    image: " + svcARef + "\n" +
		"    ports:\n" +
		"      - \"8080:80\"\n" +
		"  svcc:\n" +
		"    image: " + svcCRef + "\n"
	if err := os.WriteFile(cFile, []byte(updatedCompose), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errBuf.Reset()
	code := Run([]string{"check", "-f", cFile, "--lockfile", customLock, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 with added/removed services, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "note: service svcc not in "+customLock) {
		t.Fatalf("expected stderr note for newly added service svcc, got %q", errBuf.String())
	}
	var rep diff.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if len(rep.Services) != 1 || rep.Services[0].Service != "svca" {
		t.Fatalf("expected only locked+present service svca in report, got %+v", rep.Services)
	}

	// 2. Custom --lockfile catches :latest mutation when svca rebuilds
	pushImg(t, host, "org/svc-a:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{ExposedPorts: map[string]struct{}{"8081/tcp": {}}},
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", customLock, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 1 || !strings.Contains(out.String(), "EXPOSED_PORT_CHANGED") {
		t.Fatalf("expected custom --lockfile check --strict exit 1 EXPOSED_PORT_CHANGED, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 3. Platform mismatch exits 3
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", customLock, "--platform", "linux/arm64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "lockfile platform") {
		t.Fatalf("expected exit 3 platform mismatch, got code=%d stderr=%q", code, errBuf.String())
	}

	// 4. Corrupt JSON lockfile exits 3
	corruptLock := filepath.Join(dir, "corrupt.lock")
	if err := os.WriteFile(corruptLock, []byte("{not-valid-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", corruptLock, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "parse lockfile") {
		t.Fatalf("expected exit 3 on corrupt lockfile JSON, got code=%d stderr=%q", code, errBuf.String())
	}

	// 5. Unsupported lockfile version exits 3
	badVerLock := filepath.Join(dir, "badver.lock")
	if err := os.WriteFile(badVerLock, []byte(`{"version":99,"platform":"linux/amd64","services":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", badVerLock, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "unsupported lockfile version") {
		t.Fatalf("expected exit 3 on unsupported lockfile version, got code=%d stderr=%q", code, errBuf.String())
	}

	// 6. Missing -f Compose file reports Compose error (not missing-lockfile error)
	missingCompose := filepath.Join(dir, "nonexistent-compose.yml")
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", missingCompose}, &out, &errBuf)
	if code != 3 || strings.Contains(errBuf.String(), "no dockflight.lock found") {
		t.Fatalf("expected Compose error for missing -f file, got code=%d stderr=%q", code, errBuf.String())
	}

	// 7. --lockfile rejects combination with --target, --base-file, --git-base, --latest, --daemon
	for _, args := range [][]string{
		{"check", "-f", cFile, "--lockfile", customLock, "--target", "svca=" + svcARef},
		{"check", "-f", cFile, "--lockfile", customLock, "--base-file", cFile},
		{"check", "-f", cFile, "--lockfile", customLock, "--git-base", "HEAD"},
		{"check", "-f", cFile, "--lockfile", customLock, "--latest"},
		{"check", "-f", cFile, "--lockfile", customLock, "--daemon"},
	} {
		out.Reset()
		errBuf.Reset()
		c := Run(args, &out, &errBuf)
		if c != 3 || !strings.Contains(errBuf.String(), "--lockfile cannot be combined") {
			t.Fatalf("args %v expected exit 3 --lockfile cannot be combined, got code=%d stderr=%q", args, c, errBuf.String())
		}
	}
}

func TestM3AcceptanceCheckLatestFlavorSemver(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	dbOld := pushImg(t, host, "library/postgres:17.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:     []string{"PGDATA=/var/lib/postgresql/data"},
			Volumes: map[string]struct{}{"/var/lib/postgresql/data": {}},
		},
	})
	_ = pushImg(t, host, "library/postgres:18.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:     []string{"PGDATA=/var/lib/postgresql/18/docker"},
			Volumes: map[string]struct{}{"/var/lib/postgresql": {}},
		},
	})
	// Incompatible flavors / unflavored / prerelease tags that MUST be ignored:
	_ = pushImg(t, host, "library/postgres:18.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	_ = pushImg(t, host, "library/postgres:18.0-bookworm", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	_ = pushImg(t, host, "library/postgres:19.0-rc1-alpine", v1.ConfigFile{OS: "linux", Architecture: "amd64"})

	// Non-semver / CalVer / already-newest services that MUST be skipped with note:
	latestRef := pushImg(t, host, "org/worker:latest", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	calverRef := pushImg(t, host, "org/ubuntu:24.04", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	_ = pushImg(t, host, "org/ubuntu:26.04", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	newestRef := pushImg(t, host, "org/api:2.5.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  db:\n" +
		"    image: " + dbOld + "\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n" +
		"  worker:\n" +
		"    image: " + latestRef + "\n" +
		"  base:\n" +
		"    image: " + calverRef + "\n" +
		"  api:\n" +
		"    image: " + newestRef + "\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", cFile, "--latest", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected --latest exit 2 (DATA_PATH_OUTSIDE_MOUNT), got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}

	var rep diff.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if rep.Footer != diff.MandatoryFooter {
		t.Fatalf("expected mandatory footer, got %q", rep.Footer)
	}
	if len(rep.Services) != 1 || rep.Services[0].Service != "db" {
		t.Fatalf("expected only db evaluated, got %+v", rep.Services)
	}
	if !strings.HasSuffix(rep.Services[0].NewRef, ":18.1-alpine") {
		t.Fatalf("expected db to upgrade to :18.1-alpine (ignoring 18.0, 18.0-bookworm, 19.0-rc1-alpine), got %q", rep.Services[0].NewRef)
	}

	stderrStr := errBuf.String()
	for _, skippedSvc := range []string{"worker", "base", "api"} {
		if !strings.Contains(stderrStr, "note: service "+skippedSvc) {
			t.Fatalf("expected note: on stderr for skipped service %s, got %q", skippedSvc, stderrStr)
		}
	}

	// Fixed mount (/var/lib/postgresql) -> exit 1 (MAJOR_VERSION_BUMP HIGH)
	fixedCompose := filepath.Join(dir, "compose-fixed.yaml")
	fixedYAML := "services:\n" +
		"  db:\n" +
		"    image: " + dbOld + "\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(fixedCompose, []byte(fixedYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", fixedCompose, "--latest", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected --latest exit 1 (MAJOR_VERSION_BUMP) with fixed mount, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
}

func TestM3AcceptanceCheckDaemonMode(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	// Remote :latest has drifted (port 8080 instead of 80)
	webLatest := pushImg(t, host, "org/web:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})
	// Remote postgres has 17.1-alpine and 18.1-alpine
	pg17 := pushImg(t, host, "library/postgres:17.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Env: []string{"PGDATA=/var/lib/postgresql/data"}},
	})
	pg18 := pushImg(t, host, "library/postgres:18.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:     []string{"PGDATA=/var/lib/postgresql/18/docker"},
			Volumes: map[string]struct{}{"/var/lib/postgresql": {}},
		},
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  web:\n" +
		"    image: " + webLatest + "\n" +
		"    ports:\n" +
		"      - \"8080:80\"\n" +
		"  db:\n" +
		"    image: " + pg17 + "\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	origInspector := newDaemonInspector
	t.Cleanup(func() { newDaemonInspector = origInspector })

	// Use real daemon.CLIInspector with mock ExecFunc to verify JSON parsing + CLI wiring end-to-end.
	newDaemonInspector = func(bin string) daemon.Inspector {
		return daemon.NewCLIInspector(bin, func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) != 4 || args[0] != "image" || args[1] != "inspect" || args[2] != "--" {
				return nil, fmt.Errorf("unexpected inspect args: %v", args)
			}
			ref := args[3]
			if strings.Contains(ref, "org/web:latest") {
				return []byte(`[{
					"Id": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
					"RepoDigests": ["` + host + `/org/web@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],
					"Os": "linux",
					"Architecture": "amd64",
					"Config": {
						"ExposedPorts": {"80/tcp": {}}
					}
				}]`), nil
			}
			return []byte(`[{
				"Id": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
				"RepoDigests": ["` + host + `/library/postgres@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"],
				"Os": "linux",
				"Architecture": "amd64",
				"Config": {
					"Env": ["PGDATA=/var/lib/postgresql/data"]
				}
			}]`), nil
		})
	}

	// 1. Bare --daemon catches silent :latest port drift between local daemon and remote registry
	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", cFile, "--daemon", "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected bare --daemon --strict exit 1 on silent :latest drift, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	var bareRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &bareRep); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	var sawWebDrift bool
	for _, svc := range bareRep.Services {
		if svc.Service == "web" {
			if svc.OldSrc != "daemon" || svc.NewSrc != "remote" {
				t.Fatalf("expected web OldSrc=daemon NewSrc=remote, got %+v", svc)
			}
			for _, f := range svc.Findings {
				if f.RuleID == "EXPOSED_PORT_CHANGED" {
					sawWebDrift = true
				}
			}
		}
	}
	if !sawWebDrift {
		t.Fatalf("expected EXPOSED_PORT_CHANGED on web in bare --daemon check: %+v", bareRep.Services)
	}

	// 2. --daemon --target inspects local daemon for OldRef and remote target for NewRef
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--target", "db=" + pg18, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected --daemon --target exit 2 (DATA_PATH_OUTSIDE_MOUNT), got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	var targetRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &targetRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(targetRep.Services) != 1 || targetRep.Services[0].OldSrc != "daemon" || targetRep.Services[0].NewRef != pg18 {
		t.Fatalf("unexpected --daemon --target report: %+v", targetRep.Services)
	}

	// 3. --daemon --latest skips :latest web service cleanly and checks db 17.1-alpine -> 18.1-alpine
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--latest", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected --daemon --latest exit 2, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "note: service web") {
		t.Fatalf("expected note: for skipped :latest service under --daemon --latest, got stderr=%q", errBuf.String())
	}
	var latestRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &latestRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(latestRep.Services) != 1 || latestRep.Services[0].Service != "db" || latestRep.Services[0].OldSrc != "daemon" || !strings.HasSuffix(latestRep.Services[0].NewRef, ":18.1-alpine") {
		t.Fatalf("unexpected --daemon --latest report: %+v", latestRep.Services)
	}

	// 4. --daemon fails closed (exit 3) on daemon platform mismatch
	newDaemonInspector = func(bin string) daemon.Inspector {
		return daemon.NewCLIInspector(bin, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte(`[{
				"Id": "sha256:3333333333333333333333333333333333333333333333333333333333333333",
				"Os": "linux",
				"Architecture": "arm64",
				"Variant": "v8",
				"Config": {}
			}]`), nil
		})
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "local daemon image platform") {
		t.Fatalf("expected exit 3 on daemon platform mismatch, got code=%d stderr=%q", code, errBuf.String())
	}

	// 5. --daemon fails closed (exit 3) on daemon command failure
	newDaemonInspector = func(bin string) daemon.Inspector {
		return daemon.NewCLIInspector(bin, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, errors.New("exit status 1: Error response from daemon: No such image")
		})
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "No such image") {
		t.Fatalf("expected exit 3 on daemon command failure, got code=%d stderr=%q", code, errBuf.String())
	}

	// 6. --daemon combined with --base-file or --git-base exits 3
	for _, args := range [][]string{
		{"check", "-f", cFile, "--daemon", "--base-file", cFile},
		{"check", "-f", cFile, "--daemon", "--git-base", "HEAD"},
	} {
		out.Reset()
		errBuf.Reset()
		c := Run(args, &out, &errBuf)
		if c != 3 || !strings.Contains(errBuf.String(), "--daemon cannot be combined") {
			t.Fatalf("args %v expected exit 3 --daemon cannot be combined, got code=%d stderr=%q", args, c, errBuf.String())
		}
	}
}
