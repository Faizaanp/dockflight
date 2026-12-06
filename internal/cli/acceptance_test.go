package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func pushFixtureConfigImg(t *testing.T, host, repoTag, cfgRelPath string) string {
	t.Helper()
	f, err := os.Open(cfgRelPath)
	if err != nil {
		t.Fatalf("open fixture %s: %v", cfgRelPath, err)
	}
	defer f.Close()

	cf, err := v1.ParseConfigFile(f)
	if err != nil {
		t.Fatalf("parse fixture %s: %v", cfgRelPath, err)
	}
	return pushImg(t, host, repoTag, *cf)
}

func TestAcceptancePgUpgradeBaseFileFixtures(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushFixtureConfigImg(t, host, "library/postgres:17", filepath.Join("..", "..", "testdata", "configs", "postgres17.json"))
	newRef := pushFixtureConfigImg(t, host, "library/postgres:18", filepath.Join("..", "..", "testdata", "configs", "postgres18.json"))

	oldComposeBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "compose", "pg-upgrade.yml"))
	if err != nil {
		t.Fatalf("read pg-upgrade.yml: %v", err)
	}
	fixedComposeBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "compose", "pg-upgrade-fixed.yml"))
	if err != nil {
		t.Fatalf("read pg-upgrade-fixed.yml: %v", err)
	}

	dir := t.TempDir()
	oldCompose := filepath.Join(dir, "pg-upgrade.yml")
	fixedCompose := filepath.Join(dir, "pg-upgrade-fixed.yml")

	if err := os.WriteFile(oldCompose, []byte(strings.ReplaceAll(string(oldComposeBytes), "postgres:17", oldRef)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixedCompose, []byte(strings.ReplaceAll(string(fixedComposeBytes), "postgres:18", newRef)), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. pg-upgrade.yml -> pg-upgrade-fixed.yml via --base-file:
	//    Exits 1 for HIGH (MAJOR_VERSION_BUMP), zero CRITICAL DATA_PATH_OUTSIDE_MOUNT because new mount is /var/lib/postgresql.
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"check",
		"-f", fixedCompose,
		"--base-file", oldCompose,
		"--platform", "linux/amd64",
		"--no-cache",
		"--format", "json",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("expected exit 1 for pg-upgrade -> pg-upgrade-fixed, got code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	var rep diff.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdout.String())
	}
	if rep.ExitCode != 1 || len(rep.Services) != 1 {
		t.Fatalf("unexpected report summary: %+v", rep)
	}
	var sawMajorBump bool
	for _, f := range rep.Services[0].Findings {
		if f.Severity == diff.SeverityCritical || f.RuleID == "DATA_PATH_OUTSIDE_MOUNT" {
			t.Fatalf("expected zero CRITICAL / DATA_PATH_OUTSIDE_MOUNT findings when mount is /var/lib/postgresql, got %+v", f)
		}
		if f.RuleID == "MAJOR_VERSION_BUMP" && f.Severity == diff.SeverityHigh {
			sawMajorBump = true
		}
	}
	if !sawMajorBump {
		t.Fatalf("expected HIGH MAJOR_VERSION_BUMP finding, got %+v", rep.Services[0].Findings)
	}
	if !strings.Contains(rep.Footer, "Not checked: application config syntax") {
		t.Fatalf("expected mandatory footer, got %q", rep.Footer)
	}

	// 2. Contrast: pg-upgrade.yml (unfixed /var/lib/postgresql/data mount) -> postgres:18 exits 2 with CRITICAL DATA_PATH_OUTSIDE_MOUNT.
	var outUnfixed, errUnfixed bytes.Buffer
	codeUnfixed := Run([]string{
		"check",
		"-f", oldCompose,
		"--target", "db=" + newRef,
		"--platform", "linux/amd64",
		"--no-cache",
		"--format", "json",
	}, &outUnfixed, &errUnfixed)
	if codeUnfixed != 2 {
		t.Fatalf("expected exit 2 for unfixed pg-upgrade mount, got code=%d out=%s err=%s", codeUnfixed, outUnfixed.String(), errUnfixed.String())
	}
	if !strings.Contains(outUnfixed.String(), "DATA_PATH_OUTSIDE_MOUNT") {
		t.Fatalf("expected DATA_PATH_OUTSIDE_MOUNT in unfixed check output:\n%s", outUnfixed.String())
	}
}

func TestAcceptanceUnpinnedTagStrictExitsZero(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	pinnedRef := pushImg(t, host, "org/worker:1.2.3", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			StopSignal: "SIGTERM",
		},
	})
	// Distinct config (StopSignal INFO diff) so digest fast-path does not skip UNPINNED_TAG,
	// while ensuring no MEDIUM+ findings exist.
	pushImg(t, host, "org/worker:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			StopSignal: "SIGQUIT",
		},
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  worker:\n    image: "+pinnedRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		target string
	}{
		{name: "explicit_latest", target: "worker=" + host + "/org/worker:latest"},
		{name: "implicit_tag", target: "worker=" + host + "/org/worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run([]string{
				"check",
				"-f", cFile,
				"--target", tc.target,
				"--strict",
				"--platform", "linux/amd64",
				"--no-cache",
				"--format", "json",
			}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("UNPINNED_TAG with --strict must exit 0, got code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			var rep diff.Report
			if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
				t.Fatalf("invalid json: %v\n%s", err, stdout.String())
			}
			var sawUnpinned bool
			for _, f := range rep.Services[0].Findings {
				if f.RuleID == "UNPINNED_TAG" {
					if f.Severity != diff.SeverityInfo {
						t.Fatalf("expected UNPINNED_TAG at INFO, got %s", f.Severity)
					}
					sawUnpinned = true
				}
			}
			if !sawUnpinned {
				t.Fatalf("expected UNPINNED_TAG finding in %+v", rep.Services[0].Findings)
			}
		})
	}
}

func TestAcceptanceMediumStrictToggle(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "org/web:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"80/tcp": {}},
		},
	})
	newRef := pushImg(t, host, "org/web:1.1", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n  web:\n    image: " + oldRef + "\n    ports:\n      - \"8080:80\"\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without --strict -> exits 0 on MEDIUM finding
	var outNoStrict, errNoStrict bytes.Buffer
	codeNoStrict := Run([]string{
		"check", "-f", cFile, "--target", "web=" + newRef,
		"--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outNoStrict, &errNoStrict)
	if codeNoStrict != 0 {
		t.Fatalf("expected exit 0 without --strict on MEDIUM finding, got code=%d out=%s err=%s", codeNoStrict, outNoStrict.String(), errNoStrict.String())
	}
	if !strings.Contains(outNoStrict.String(), "EXPOSED_PORT_CHANGED") {
		t.Fatalf("expected EXPOSED_PORT_CHANGED in output:\n%s", outNoStrict.String())
	}

	// With --strict -> exits 1 on MEDIUM finding
	var outStrict, errStrict bytes.Buffer
	codeStrict := Run([]string{
		"check", "-f", cFile, "--target", "web=" + newRef,
		"--strict", "--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outStrict, &errStrict)
	if codeStrict != 1 {
		t.Fatalf("expected exit 1 with --strict on MEDIUM finding, got code=%d out=%s err=%s", codeStrict, outStrict.String(), errStrict.String())
	}
}

func TestAcceptanceRegistryHTTPStatusErrorsExit3(t *testing.T) {
	regHandler := registry.New()
	var forceStatus atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if st := int(forceStatus.Load()); st != 0 {
			w.WriteHeader(st)
			return
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "org/app:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})
	newRef := pushImg(t, host, "org/app:2.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  app:\n    image: "+oldRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 404 Not Found
	missingRef := host + "/org/app:missing-tag"
	var out404, err404 bytes.Buffer
	code404 := Run([]string{
		"check", "-f", cFile, "--target", "app=" + missingRef,
		"--platform", "linux/amd64", "--no-cache",
	}, &out404, &err404)
	if code404 != 3 || !strings.Contains(err404.String(), "404") || !strings.Contains(err404.String(), missingRef) {
		t.Fatalf("expected exit 3 with actionable 404 naming %q, got code=%d stderr=%q", missingRef, code404, err404.String())
	}

	// 2. 401 Unauthorized
	forceStatus.Store(http.StatusUnauthorized)
	var out401, err401 bytes.Buffer
	code401 := Run([]string{
		"check", "-f", cFile, "--target", "app=" + newRef,
		"--platform", "linux/amd64", "--no-cache",
	}, &out401, &err401)
	if code401 != 3 || !strings.Contains(err401.String(), "docker login") || !strings.Contains(err401.String(), host) {
		t.Fatalf("expected exit 3 with actionable 401 naming host and docker login, got code=%d stderr=%q", code401, err401.String())
	}

	// 3. 429 Too Many Requests
	forceStatus.Store(http.StatusTooManyRequests)
	var out429, err429 bytes.Buffer
	code429 := Run([]string{
		"check", "-f", cFile, "--target", "app=" + newRef,
		"--platform", "linux/amd64", "--no-cache",
	}, &out429, &err429)
	if code429 != 3 || !strings.Contains(err429.String(), "429") || !strings.Contains(err429.String(), "100") || !strings.Contains(err429.String(), "200") {
		t.Fatalf("expected exit 3 with actionable 429 citing Docker Hub limits, got code=%d stderr=%q", code429, err429.String())
	}
}

func TestAcceptancePlatformDroppedArm64Exit2(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	// old image supports linux/arm64, new image only ships linux/amd64
	oldRef := pushImg(t, host, "org/svc:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "arm64", Variant: "v8",
	})
	amdOnlyRef := pushImg(t, host, "org/svc:2.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  svc:\n    image: "+oldRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"check", "-f", cFile,
		"--target", "svc=" + amdOnlyRef,
		"--platform", "linux/arm64",
		"--no-cache",
		"--format", "json",
	}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2 for dropped linux/arm64 platform, got code=%d out=%s err=%s", code, stdout.String(), stderr.String())
	}
	var rep diff.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout.String())
	}
	if len(rep.Services) != 1 || len(rep.Services[0].Findings) != 1 {
		t.Fatalf("expected 1 PLATFORM_DROPPED finding, got %+v", rep.Services)
	}
	f := rep.Services[0].Findings[0]
	if f.RuleID != "PLATFORM_DROPPED" || f.Severity != diff.SeverityCritical {
		t.Fatalf("expected CRITICAL PLATFORM_DROPPED, got %+v", f)
	}
}

func TestAcceptanceCompiledBinarySmoke(t *testing.T) {
	binName := "dockflight"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)

	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/dockflight")
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(buildOut))
	}

	// 1. Bare `dockflight check` -> exit 3 with exact locked hint
	var bareOut, bareErr bytes.Buffer
	bareCmd := exec.Command(binPath, "check")
	bareCmd.Stdout = &bareOut
	bareCmd.Stderr = &bareErr
	err := bareCmd.Run()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("expected bare `dockflight check` exit 3, got err=%v stdout=%q stderr=%q", err, bareOut.String(), bareErr.String())
	}
	wantHint := "specify --target, --base-file, or --git-base (lockfile/daemon support in v0.3)"
	if !strings.Contains(bareErr.String(), wantHint) {
		t.Fatalf("expected exact locked hint %q on stderr, got %q", wantHint, bareErr.String())
	}

	// 2. Compiled binary `dockflight diff` against httptest registry -> exit 2 (PLATFORM_DROPPED) and exit 0 (same image) + mandatory footer
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	pushSimple := func(repoTag string, cfg v1.ConfigFile) string {
		img, err := mutate.ConfigFile(empty.Image, &cfg)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := name.ParseReference(host + "/" + repoTag)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(ref, img); err != nil {
			t.Fatal(err)
		}
		return host + "/" + repoTag
	}

	amdRef := pushSimple("smoke/app:1.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	armRef := pushSimple("smoke/app:2.0", v1.ConfigFile{OS: "linux", Architecture: "arm64", Variant: "v8"})

	var diffOut2, diffErr2 bytes.Buffer
	diffCmd2 := exec.Command(binPath, "diff", "--platform", "linux/amd64", "--no-cache", amdRef, armRef)
	diffCmd2.Stdout = &diffOut2
	diffCmd2.Stderr = &diffErr2
	err = diffCmd2.Run()
	exitErr, ok = err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("expected compiled `dockflight diff` exit 2, got err=%v out=%q stderr=%q", err, diffOut2.String(), diffErr2.String())
	}
	if !strings.Contains(diffOut2.String(), "PLATFORM_DROPPED") || !strings.Contains(diffOut2.String(), "Not checked: application config syntax") {
		t.Fatalf("expected PLATFORM_DROPPED and mandatory footer in diff stdout:\n%s", diffOut2.String())
	}

	var diffOut0, diffErr0 bytes.Buffer
	diffCmd0 := exec.Command(binPath, "diff", "--platform", "linux/amd64", "--no-cache", amdRef, amdRef)
	diffCmd0.Stdout = &diffOut0
	diffCmd0.Stderr = &diffErr0
	if err := diffCmd0.Run(); err != nil {
		t.Fatalf("expected compiled `dockflight diff` identical exit 0, got err=%v out=%q stderr=%q", err, diffOut0.String(), diffErr0.String())
	}
	if !strings.Contains(diffOut0.String(), "Not checked: application config syntax") {
		t.Fatalf("expected mandatory footer in diff exit-0 stdout:\n%s", diffOut0.String())
	}
}
