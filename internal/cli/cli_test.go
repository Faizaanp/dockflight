package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faizaanp/dockflight/internal/compose"
	"github.com/faizaanp/dockflight/internal/daemon"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/lock"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/releases"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func pushImg(t *testing.T, host, repoTag string, cfg v1.ConfigFile) string {
	t.Helper()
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

func TestCLICheckPostgresCatchSecretSafetyAndBareCheckExit3(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "library/postgres:17", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:        []string{"PGDATA=/var/lib/postgresql/data"},
			Volumes:    map[string]struct{}{"/var/lib/postgresql/data": {}},
			Entrypoint: []string{"docker-entrypoint.sh"},
			WorkingDir: "/",
		},
	})
	newRef := pushImg(t, host, "library/postgres:18", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:        []string{"PGDATA=/var/lib/postgresql/18/docker"},
			Volumes:    map[string]struct{}{"/var/lib/postgresql": {}},
			Entrypoint: []string{"/usr/local/bin/docker-entrypoint.sh"},
			WorkingDir: "/var/lib/postgresql",
		},
	})

	dir := t.TempDir()
	dotEnvSecret := "SENTINEL_DOTENV_SECRET_XYZ987"
	envSecret := "SENTINEL_ENV_SECRET_ABC123"
	envFileSecret := "SENTINEL_ENVFILE_SECRET_DEF456"

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_PASS="+dotEnvSecret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db.env"), []byte("EXTRA_SECRET="+envFileSecret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  db:\n" +
		"    image: " + oldRef + "\n" +
		"    environment:\n" +
		"      POSTGRES_PASSWORD: " + envSecret + "\n" +
		"    env_file:\n" +
		"      - db.env\n" +
		"    command: [\"./run.sh\", \"--token=${DB_PASS}\"]\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Bare `dockflight check` with no lockfile/target/base -> exits 3 with v0.3 guidance
	var outBare, errBare bytes.Buffer
	codeBare := Run([]string{"check", "-f", cFile}, &outBare, &errBare)
	wantBare := "no dockflight.lock found; run 'dockflight lock', pass --daemon, or specify --target, --base-file, --git-base, or --latest"
	if codeBare != 3 || !strings.Contains(errBare.String(), wantBare) {
		t.Fatalf("expected bare check exit 3 with %q, got code=%d stderr=%q", wantBare, codeBare, errBare.String())
	}

	// 2. Mutual exclusivity -> exits 3
	for _, args := range [][]string{
		{"check", "-f", cFile, "--target", "db=" + newRef, "--base-file", cFile},
		{"check", "-f", cFile, "--base-file", cFile, "--git-base", "HEAD"},
		{"check", "-f", cFile, "--target", "db=" + newRef, "--git-base", "HEAD"},
	} {
		var o, e bytes.Buffer
		c := Run(args, &o, &e)
		if c != 3 || !strings.Contains(e.String(), "mutually exclusive") {
			t.Fatalf("args %v expected exit 3 mutually exclusive, got code=%d stderr=%q", args, c, e.String())
		}
	}

	// 3. Check across table, json, markdown -> exits 2 (CRITICAL), catches Rule 2/5/10, mandatory footer, ZERO secret sentinel leak
	for _, fName := range []string{"table", "json", "markdown"} {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"check", "-f", cFile, "--target", "db=" + newRef, "--platform", "linux/amd64", "--no-cache", "--format", fName}, &stdout, &stderr)
		if code != 2 {
			t.Fatalf("format %s expected exit 2, got %d (stderr: %s)", fName, code, stderr.String())
		}
		combined := stdout.String() + stderr.String()
		for _, secret := range []string{dotEnvSecret, envSecret, envFileSecret} {
			if strings.Contains(combined, secret) {
				t.Fatalf("CRITICAL SECURITY BUG: secret %q leaked in %s output!\n%s", secret, fName, combined)
			}
		}
		for _, rule := range []string{"DATA_PATH_OUTSIDE_MOUNT", "ENTRYPOINT_CHANGED", "WORKDIR_CHANGED"} {
			if !strings.Contains(stdout.String(), rule) {
				t.Fatalf("expected %s in %s output:\n%s", rule, fName, stdout.String())
			}
		}
		if !strings.Contains(stdout.String(), "Not checked: application config syntax") {
			t.Fatalf("expected mandatory footer in %s output:\n%s", fName, stdout.String())
		}
	}
}

func TestCLIDiffAndBaseFileEmptyPairsAndErrors(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	imgA := pushImg(t, host, "org/web:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"80/tcp": {}},
		},
	})
	imgB := pushImg(t, host, "org/web:2.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})
	imgArmOnly := pushImg(t, host, "org/web:arm", v1.ConfigFile{
		OS: "linux", Architecture: "arm64", Variant: "v8",
	})

	// 1. Standalone diff: MEDIUM finding -> exit 0 without --strict, exit 1 with --strict
	var out0, err0 bytes.Buffer
	code0 := Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", "--format", "json", imgA, imgB}, &out0, &err0)
	if code0 != 0 {
		t.Fatalf("expected diff exit 0 without --strict, got %d (stderr: %s)", code0, err0.String())
	}
	var rep diff.Report
	if err := json.Unmarshal(out0.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json from diff: %v\n%s", err, out0.String())
	}
	if rep.Mode != "diff" || !strings.Contains(rep.Footer, "Not checked: application config syntax") {
		t.Fatalf("unexpected diff report metadata: %+v", rep)
	}

	var outStrict, errStrict bytes.Buffer
	codeStrict := Run([]string{"diff", "--strict", "--platform", "linux/amd64", "--no-cache", imgA, imgB}, &outStrict, &errStrict)
	if codeStrict != 1 {
		t.Fatalf("expected diff --strict exit 1 on MEDIUM, got %d (stderr: %s)", codeStrict, errStrict.String())
	}
	if !strings.Contains(outStrict.String(), "Not checked: application config syntax") {
		t.Fatalf("expected mandatory footer in diff table output:\n%s", outStrict.String())
	}

	// 2. Standalone diff with dropped platform -> exit 2 (CRITICAL)
	var outCrit, errCrit bytes.Buffer
	codeCrit := Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", imgA, imgArmOnly}, &outCrit, &errCrit)
	if codeCrit != 2 || !strings.Contains(outCrit.String(), "PLATFORM_DROPPED") {
		t.Fatalf("expected diff exit 2 PLATFORM_DROPPED, got code=%d out=%q err=%q", codeCrit, outCrit.String(), errCrit.String())
	}

	// 3. Base-file with zero changed services -> empty pairs renders cleanly with exit 0
	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  web:\n    image: "+imgA+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var outEmpty, errEmpty bytes.Buffer
	codeEmpty := Run([]string{"check", "-f", cFile, "--base-file", cFile, "--format", "json", "--no-cache"}, &outEmpty, &errEmpty)
	if codeEmpty != 0 {
		t.Fatalf("expected empty pairs check exit 0, got %d (stderr: %s)", codeEmpty, errEmpty.String())
	}
	if !strings.Contains(outEmpty.String(), `"services": []`) || !strings.Contains(outEmpty.String(), "Not checked: application config syntax") {
		t.Fatalf("unexpected empty pairs JSON output:\n%s", outEmpty.String())
	}

	// 4. Error handling -> exit 3 with "error: ..." on stderr
	for _, badArgs := range [][]string{
		{"diff", imgA},
		{"unknown-cmd"},
		{"diff", "--format", "xml", "--platform", "linux/amd64", "--no-cache", imgA, imgB},
		{"check", "-f", cFile, "--target", "web=" + imgB, "--platform", "badplatform"},
	} {
		var o, e bytes.Buffer
		c := Run(badArgs, &o, &e)
		if c != 3 || !strings.Contains(e.String(), "error:") {
			t.Fatalf("badArgs %v expected exit 3 with error:, got code=%d stderr=%q", badArgs, c, e.String())
		}
	}

	// 5. Git-base end-to-end + --concurrency 0 clamp
	if _, err := exec.LookPath("git"); err == nil {
		repoDir := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repoDir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
			}
		}
		runGit("init")
		runGit("config", "user.email", "test@example.com")
		runGit("config", "user.name", "Test")
		gcFile := filepath.Join(repoDir, "compose.yaml")
		if err := os.WriteFile(gcFile, []byte("services:\n  web:\n    image: "+imgA+"\n    ports:\n      - \"8080:80\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", ".")
		runGit("commit", "-m", "base")
		if err := os.WriteFile(gcFile, []byte("services:\n  web:\n    image: "+imgB+"\n    ports:\n      - \"8080:80\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var outGit, errGit bytes.Buffer
		codeGit := Run([]string{"check", "-f", gcFile, "--git-base", "HEAD", "--concurrency", "0", "--platform", "linux/amd64", "--no-cache", "--strict"}, &outGit, &errGit)
		if codeGit != 1 || !strings.Contains(outGit.String(), "EXPOSED_PORT_CHANGED") {
			t.Fatalf("expected git-base --strict exit 1 with EXPOSED_PORT_CHANGED, got code=%d out=%q err=%q", codeGit, outGit.String(), errGit.String())
		}
	}
}

func TestCLICheckReleaseNotesAdvisoryAndNoReleasesFlag(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	regSrv := httptest.NewServer(registry.New())
	defer regSrv.Close()
	host := strings.TrimPrefix(regSrv.URL, "http://")

	oldRef := pushImg(t, host, "org/proxy:v2.11.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})
	newRef := pushImg(t, host, "org/proxy:v3.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})
	armOnlyRef := pushImg(t, host, "org/proxy:v3.0.0-arm", v1.ConfigFile{
		OS: "linux", Architecture: "arm64", Variant: "v8",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})

	var ghHits atomic.Int32
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		if r.URL.Path != "/repos/traefik/traefik/releases" {
			t.Fatalf("unexpected GitHub API path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name":   "v3.0.0",
				"html_url":   "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				"body":       "Breaking change: TRAEFIK_API_DASHBOARD and /etc/traefik config layout changed.",
				"draft":      false,
				"prerelease": false,
			},
		})
	}))
	defer ghSrv.Close()

	origScanner := newReleaseScanner
	newReleaseScanner = func() *releases.Scanner {
		return releases.NewScanner(releases.ScannerOptions{APIBaseURL: ghSrv.URL})
	}
	t.Cleanup(func() {
		newReleaseScanner = origScanner
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  proxy:\n" +
		"    image: " + oldRef + "\n" +
		"    environment:\n" +
		"      TRAEFIK_API_DASHBOARD: \"true\"\n" +
		"    volumes:\n" +
		"      - ./traefik:/etc/traefik\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Default (without --no-releases): RELEASE_NOTES_ADVISORY (MEDIUM) -> exits 0 without --strict
	var outDefault, errDefault bytes.Buffer
	codeDefault := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + newRef,
		"--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outDefault, &errDefault)
	if codeDefault != 0 {
		t.Fatalf("expected exit 0 without --strict on MEDIUM advisory, got code=%d out=%s err=%s", codeDefault, outDefault.String(), errDefault.String())
	}
	var repDefault diff.Report
	if err := json.Unmarshal(outDefault.Bytes(), &repDefault); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, outDefault.String())
	}
	var sawAdvisory bool
	for _, f := range repDefault.Services[0].Findings {
		if f.RuleID == "RELEASE_NOTES_ADVISORY" {
			if f.Severity != diff.SeverityMedium {
				t.Fatalf("expected MEDIUM RELEASE_NOTES_ADVISORY, got %s", f.Severity)
			}
			sawAdvisory = true
		}
	}
	if !sawAdvisory {
		t.Fatalf("expected RELEASE_NOTES_ADVISORY in findings, got %+v", repDefault.Services[0].Findings)
	}
	if ghHits.Load() != 1 {
		t.Fatalf("expected 1 GitHub API call, got %d", ghHits.Load())
	}

	// 2. With --strict: MEDIUM RELEASE_NOTES_ADVISORY exits 1
	var outStrict, errStrict bytes.Buffer
	codeStrict := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + newRef,
		"--strict", "--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outStrict, &errStrict)
	if codeStrict != 1 {
		t.Fatalf("expected exit 1 with --strict on MEDIUM advisory, got code=%d out=%s err=%s", codeStrict, outStrict.String(), errStrict.String())
	}

	// 3. With --no-releases: zero advisory findings and zero GitHub API calls
	hitsBeforeNoRel := ghHits.Load()
	var outNoRel, errNoRel bytes.Buffer
	codeNoRel := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + newRef,
		"--no-releases", "--strict", "--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outNoRel, &errNoRel)
	if codeNoRel != 0 {
		t.Fatalf("expected exit 0 with --no-releases (only INFO MAJOR_VERSION_BUMP), got code=%d out=%s err=%s", codeNoRel, outNoRel.String(), errNoRel.String())
	}
	if strings.Contains(outNoRel.String(), "RELEASE_NOTES_ADVISORY") {
		t.Fatalf("expected RELEASE_NOTES_ADVISORY suppressed with --no-releases:\n%s", outNoRel.String())
	}
	if ghHits.Load() != hitsBeforeNoRel {
		t.Fatalf("expected 0 GitHub API calls with --no-releases, got %d new calls", ghHits.Load()-hitsBeforeNoRel)
	}

	// 4. Unsupported platform (!newSnap.PlatformSupported): skips Scan with zero GitHub API calls
	hitsBeforeUnsupported := ghHits.Load()
	var outUnsupported, errUnsupported bytes.Buffer
	codeUnsupported := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + armOnlyRef,
		"--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outUnsupported, &errUnsupported)
	if codeUnsupported != 2 || !strings.Contains(outUnsupported.String(), "PLATFORM_DROPPED") {
		t.Fatalf("expected exit 2 PLATFORM_DROPPED, got code=%d out=%s err=%s", codeUnsupported, outUnsupported.String(), errUnsupported.String())
	}
	if ghHits.Load() != hitsBeforeUnsupported {
		t.Fatalf("expected 0 GitHub API calls when platform unsupported, got %d new calls", ghHits.Load()-hitsBeforeUnsupported)
	}
}

func TestEarlyFormatValidationCommaFileAndVersion(t *testing.T) {
	// 1. Invalid --format must fail BEFORE any registry I/O
	var regHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		regHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	var out, errBuf bytes.Buffer
	code := Run([]string{"diff", "--format", "bogus", host + "/a:1", host + "/a:2"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "unsupported --format") {
		t.Fatalf("expected exit 3 unsupported --format, got code=%d stderr=%q", code, errBuf.String())
	}
	if regHits.Load() != 0 {
		t.Fatalf("expected 0 registry calls when --format is invalid, got %d", regHits.Load())
	}

	// 2. -f with comma in filename must NOT split on comma
	regSrv := httptest.NewServer(registry.New())
	defer regSrv.Close()
	rHost := strings.TrimPrefix(regSrv.URL, "http://")
	ref := pushImg(t, rHost, "app:1", v1.ConfigFile{OS: "linux", Architecture: "amd64"})

	dir := t.TempDir()
	commaFile := filepath.Join(dir, "compose,prod.yaml")
	if err := os.WriteFile(commaFile, []byte("services:\n  web:\n    image: "+ref+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", commaFile, "--target", "web=" + ref, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 for comma filename, got code=%d stderr=%q", code, errBuf.String())
	}

	// 3. --version prints Version
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"--version"}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), Version) {
		t.Fatalf("expected --version to print %s, got code=%d out=%q", Version, code, out.String())
	}

	// 4. Negative --timeout rejected upfront with exit 3
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"diff", "--timeout", "-1s", rHost + "/a:1", rHost + "/a:2"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "invalid --timeout") {
		t.Fatalf("expected exit 3 invalid --timeout, got code=%d stderr=%q", code, errBuf.String())
	}
}

type mockDaemonInspector struct {
	fn func(ctx context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error)
}

func (m *mockDaemonInspector) InspectLocalImage(ctx context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error) {
	return m.fn(ctx, rawRef, target)
}

func TestCLIM3FlagValidationAndComposeBeforeLockfileOrdering(t *testing.T) {
	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  web:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockFile := filepath.Join(dir, "custom.lock")

	// 1. Compose-before-lockfile ordering: missing Compose file must report Compose error, not missing lockfile
	missingCompose := filepath.Join(dir, "missing-compose.yaml")
	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", missingCompose}, &out, &errBuf)
	if code != 3 || strings.Contains(errBuf.String(), "no dockflight.lock found") {
		t.Fatalf("expected Compose error (not missing lockfile) for missing -f, got code=%d stderr=%q", code, errBuf.String())
	}

	// 2. Mutual exclusivity for --latest, --lockfile, --daemon
	cases := []struct {
		args    []string
		wantSub string
	}{
		{[]string{"check", "-f", cFile, "--latest", "--target", "web=nginx:1.26"}, "mutually exclusive"},
		{[]string{"check", "-f", cFile, "--latest", "--base-file", cFile}, "mutually exclusive"},
		{[]string{"check", "-f", cFile, "--latest", "--git-base", "HEAD"}, "mutually exclusive"},
		{[]string{"check", "-f", cFile, "--lockfile", lockFile, "--target", "web=nginx:1.26"}, "--lockfile cannot be combined"},
		{[]string{"check", "-f", cFile, "--lockfile", lockFile, "--base-file", cFile}, "--lockfile cannot be combined"},
		{[]string{"check", "-f", cFile, "--lockfile", lockFile, "--git-base", "HEAD"}, "--lockfile cannot be combined"},
		{[]string{"check", "-f", cFile, "--lockfile", lockFile, "--latest"}, "--lockfile cannot be combined"},
		{[]string{"check", "-f", cFile, "--lockfile", lockFile, "--daemon"}, "--lockfile cannot be combined"},
		{[]string{"check", "-f", cFile, "--lockfile", ""}, "--lockfile cannot be empty"},
		{[]string{"check", "-f", cFile, "--daemon", "--base-file", cFile}, "--daemon cannot be combined"},
		{[]string{"check", "-f", cFile, "--daemon", "--git-base", "HEAD"}, "--daemon cannot be combined"},
	}
	for _, tc := range cases {
		out.Reset()
		errBuf.Reset()
		c := Run(tc.args, &out, &errBuf)
		if c != 3 || !strings.Contains(errBuf.String(), tc.wantSub) {
			t.Fatalf("args %v expected exit 3 containing %q, got code=%d stderr=%q", tc.args, tc.wantSub, c, errBuf.String())
		}
	}

	// 3. Explicit missing --lockfile reports file error rather than default guidance
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", lockFile}, &out, &errBuf)
	if code != 3 || strings.Contains(errBuf.String(), "no dockflight.lock found") {
		t.Fatalf("expected explicit missing --lockfile error, got code=%d stderr=%q", code, errBuf.String())
	}
}

func TestCLILockAndBareCheckFlow(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	appRef := pushImg(t, host, "org/app:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"80/tcp": {}},
		},
	})
	armOnlyRef := pushImg(t, host, "org/armonly:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "arm64", Variant: "v8",
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  app:\n" +
		"    image: " + appRef + "\n" +
		"    ports:\n" +
		"      - \"8080:80\"\n" +
		"  builder:\n" +
		"    build: .\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. `dockflight lock` writes dockflight.lock alongside compose.yaml, skipping build:-only service
	var out, errBuf bytes.Buffer
	code := Run([]string{"lock", "-f", cFile, "--platform", "linux/amd64", "--no-cache"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("dockflight lock failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	lockPath := filepath.Join(dir, lock.DefaultFileName)
	lf, err := lock.Read(lockPath)
	if err != nil {
		t.Fatalf("lock.Read(%s) failed: %v", lockPath, err)
	}
	if _, hasBuilder := lf.Services["builder"]; hasBuilder {
		t.Fatalf("expected build:-only service to be skipped in lockfile: %+v", lf.Services)
	}
	if _, hasApp := lf.Services["app"]; !hasApp {
		t.Fatalf("expected app service in lockfile: %+v", lf.Services)
	}

	// 2. Bare `dockflight check` with matching digest exits 0
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected bare check exit 0 when digests match, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 3. Push mutable :latest rebuild with changed EXPOSE -> bare `dockflight check` catches it (MEDIUM -> exit 1 with --strict)
	pushImg(t, host, "org/app:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		},
	})
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--strict"}, &out, &errBuf)
	if code != 1 || !strings.Contains(out.String(), "EXPOSED_PORT_CHANGED") {
		t.Fatalf("expected bare check --strict exit 1 EXPOSED_PORT_CHANGED, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 4. Newly added service in compose.yaml not in lockfile is skipped cleanly with note: on stderr
	composeWithNew := composeYAML + "  sidecar:\n    image: " + appRef + "\n"
	if err := os.WriteFile(cFile, []byte(composeWithNew), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 0 || !strings.Contains(errBuf.String(), "note: service sidecar not in") {
		t.Fatalf("expected note for unlocked service sidecar and exit 0, got code=%d err=%q", code, errBuf.String())
	}

	// 5. Platform mismatch between lockfile and --platform fails closed (exit 3)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--platform", "linux/arm64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "lockfile platform") {
		t.Fatalf("expected exit 3 platform mismatch, got code=%d stderr=%q", code, errBuf.String())
	}

	// 6. Lockfile service with empty image or index_digest fails closed (exit 3)
	badLF := lf
	badLF.Services["app"] = lock.LockedService{Image: appRef, IndexDigest: ""}
	badLockPath := filepath.Join(dir, "bad.lock")
	if err := lock.Write(badLockPath, badLF); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--lockfile", badLockPath, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "empty image or index_digest") {
		t.Fatalf("expected exit 3 empty digest error, got code=%d stderr=%q", code, errBuf.String())
	}

	// 7. `dockflight lock` fails closed (exit 3) when target platform is unsupported
	armCompose := filepath.Join(dir, "arm-compose.yaml")
	if err := os.WriteFile(armCompose, []byte("services:\n  arm:\n    image: "+armOnlyRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"lock", "-f", armCompose, "--platform", "linux/amd64", "--no-cache"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "not supported by image") {
		t.Fatalf("expected lock exit 3 on unsupported platform, got code=%d stderr=%q", code, errBuf.String())
	}
}

func TestCLILatestAndDaemonModes(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	dbOld := pushImg(t, host, "library/postgres:17.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Env: []string{"PGDATA=/var/lib/postgresql/data"}},
	})
	_ = pushImg(t, host, "library/postgres:18.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Env: []string{"PGDATA=/var/lib/postgresql/18/docker"}},
	})
	_ = pushImg(t, host, "library/postgres:19.0-bookworm", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})
	_ = pushImg(t, host, "library/postgres:19.0-alpine-rc1", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})
	cacheLatest := pushImg(t, host, "library/redis:latest", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
	})

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  db:\n" +
		"    image: " + dbOld + "\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n" +
		"  cache:\n" +
		"    image: " + cacheLatest + "\n" +
		"    ports:\n" +
		"      - \"6379:6379\"\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. --latest picks 18.1-alpine (never 19.0-bookworm or 19.0-alpine-rc1), skips :latest with note: on stderr
	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", cFile, "--latest", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected --latest exit 2 (DATA_PATH_OUTSIDE_MOUNT), got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "note: service cache") {
		t.Fatalf("expected note: for skipped :latest service, got stderr=%q", errBuf.String())
	}
	var rep diff.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if len(rep.Services) != 1 || rep.Services[0].Service != "db" || !strings.HasSuffix(rep.Services[0].NewRef, ":18.1-alpine") {
		t.Fatalf("unexpected --latest report services: %+v", rep.Services)
	}

	// 2. --daemon bare, --daemon --target, --daemon --latest, and fail-closed platform/error checks
	origInspector := newDaemonInspector
	t.Cleanup(func() { newDaemonInspector = origInspector })

	var seenBin string
	newDaemonInspector = func(bin string) daemon.Inspector {
		seenBin = bin
		return &mockDaemonInspector{
			fn: func(_ context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error) {
				if strings.Contains(rawRef, "redis:latest") {
					snap := oci.SnapshotFromConfigFile(rawRef, &v1.ConfigFile{
						OS: "linux", Architecture: "amd64",
						Config: v1.Config{ExposedPorts: map[string]struct{}{"6379/tcp": {}}},
					}, target)
					snap.Source = "daemon"
					snap.ManifestDigest = "sha256:localredis"
					snap.AvailablePlatforms = []diff.PlatformSpec{{OS: "linux", Arch: "amd64"}}
					return snap, nil
				}
				snap := oci.SnapshotFromConfigFile(rawRef, &v1.ConfigFile{
					OS: "linux", Architecture: "amd64",
					Config: v1.Config{Env: []string{"PGDATA=/var/lib/postgresql/data"}},
				}, target)
				snap.Source = "daemon"
				snap.ManifestDigest = "sha256:localpg"
				snap.AvailablePlatforms = []diff.PlatformSpec{{OS: "linux", Arch: "amd64"}}
				return snap, nil
			},
		}
	}

	// 2a. --daemon --latest skips cache (:latest) and diffs local db vs remote 18.1-alpine
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--daemon-bin", "podman", "--latest", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected --daemon --latest exit 2, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if seenBin != "podman" {
		t.Fatalf("expected --daemon-bin podman, got %q", seenBin)
	}
	var daemonRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &daemonRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(daemonRep.Services) != 1 || daemonRep.Services[0].OldSrc != "daemon" || !strings.HasSuffix(daemonRep.Services[0].NewRef, ":18.1-alpine") {
		t.Fatalf("unexpected --daemon --latest report: %+v", daemonRep.Services)
	}

	// 2b. --daemon bare detects port drift on cache (:latest) between local daemon and registry
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 1 || !strings.Contains(out.String(), "EXPOSED_PORT_CHANGED") {
		t.Fatalf("expected bare --daemon --strict exit 1 EXPOSED_PORT_CHANGED, got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 2c. --daemon fails closed (exit 3) when !oldSnap.PlatformSupported
	newDaemonInspector = func(_ string) daemon.Inspector {
		return &mockDaemonInspector{
			fn: func(_ context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error) {
				snap := oci.SnapshotFromConfigFile(rawRef, &v1.ConfigFile{
					OS: "linux", Architecture: "arm64", Variant: "v8",
				}, target)
				snap.Source = "daemon"
				snap.AvailablePlatforms = []diff.PlatformSpec{{OS: "linux", Arch: "arm64", Variant: "v8"}}
				return snap, nil
			},
		}
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--target", "db=" + dbOld, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "local daemon image platform") {
		t.Fatalf("expected exit 3 on daemon platform mismatch, got code=%d stderr=%q", code, errBuf.String())
	}

	// 2d. --daemon fails closed (exit 3) when daemon command errors
	newDaemonInspector = func(_ string) daemon.Inspector {
		return &mockDaemonInspector{
			fn: func(_ context.Context, rawRef string, _ diff.PlatformSpec) (*diff.ImageSnapshot, error) {
				return nil, fmt.Errorf("docker image inspect %q failed: %w", rawRef, errors.New("No such image"))
			},
		}
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--daemon", "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "No such image") {
		t.Fatalf("expected exit 3 on daemon error, got code=%d stderr=%q", code, errBuf.String())
	}
}

func TestCLITimeoutNeverFailsOpenAndSubcommandVersion(t *testing.T) {
	reg := registry.New()
	var slow atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slow.Load() {
			select {
			case <-time.After(100 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		reg.ServeHTTP(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "library/redis:7", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	newRef := pushImg(t, host, "library/redis:8", v1.ConfigFile{OS: "linux", Architecture: "amd64"})

	// 1. Direct semaphore-cancel test: pre-cancelled context must ALWAYS return an error (never fail open).
	client, err := oci.NewClient(oci.ClientOptions{Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"}, NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	pairs := []compose.TargetPair{{
		Service: "cache",
		OldRef:  oldRef,
		NewRef:  newRef,
		Spec:    &diff.ServiceSpec{Name: "cache", Image: oldRef},
	}}
	for i := 0; i < 50; i++ {
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		reps, err := evaluatePairsConcurrently(cancelledCtx, client, nil, nil, nil, pairs, diff.PlatformSpec{OS: "linux", Arch: "amd64"}, 4)
		if err == nil || len(reps) > 0 {
			t.Fatalf("iteration %d: pre-cancelled evaluatePairsConcurrently failed open: reps=%+v err=%v", i, reps, err)
		}
	}

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  cache:\n    image: "+oldRef+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. End-to-end CLI timeout test against slow registry: must ALWAYS exit 3 (never fail open to 0).
	slow.Store(true)
	for i := 0; i < 10; i++ {
		var stdout, stderr bytes.Buffer
		code := Run([]string{"check", "-f", cFile, "--target", "cache=" + newRef, "--timeout", "15ms", "--no-cache", "--no-releases"}, &stdout, &stderr)
		if code != 3 {
			t.Fatalf("iteration %d: --timeout 15ms failed open with exit %d (stdout=%q stderr=%q)", i, code, stdout.String(), stderr.String())
		}
		if strings.Contains(stdout.String(), "0 issues") {
			t.Fatalf("iteration %d: --timeout 15ms rendered false-clean report: %q", i, stdout.String())
		}
	}

	// 3. --version must exit 0 on root and all subcommands
	for _, args := range [][]string{
		{"--version"},
		{"check", "--version"},
		{"diff", "--version"},
		{"lock", "--version"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 0 || !strings.Contains(stdout.String(), Version) {
			t.Fatalf("args %v: expected exit 0 with version %q, got code=%d stdout=%q stderr=%q", args, Version, code, stdout.String(), stderr.String())
		}
	}
}

func TestCLIM4FlagValidationAndDiffKB(t *testing.T) {
	if Version != "v0.4.0" {
		t.Fatalf("Version = %q, want v0.4.0", Version)
	}

	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  web:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()

	for _, tc := range []struct {
		args    []string
		wantSub string
	}{
		{[]string{"check", "--recursive", ""}, "--recursive cannot be empty"},
		{[]string{"check", "--recursive", "   "}, "--recursive cannot be empty"},
		{[]string{"check", "--recursive", dir, "-f", cFile}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", dir, "--target", "web=nginx:1.26"}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", dir, "--base-file", cFile}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", dir, "--lockfile", filepath.Join(dir, "dockflight.lock")}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", emptyDir}, "no Compose files found"},
		{[]string{"check", "--recursive", dir}, "no dockflight.lock found in any discovered stack"},
	} {
		var out, errBuf bytes.Buffer
		c := Run(tc.args, &out, &errBuf)
		if c != 3 || !strings.Contains(errBuf.String(), tc.wantSub) {
			t.Fatalf("args %v: expected exit 3 containing %q, got code=%d stderr=%q", tc.args, tc.wantSub, c, errBuf.String())
		}
	}

	// Verify standalone `dockflight diff` evaluates embedded KB rules and renders SARIF
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "library/traefik:2.11", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "2.11"}},
	})
	newRef := pushImg(t, host, "library/traefik:3.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "3.0"}},
	})

	var out, errBuf bytes.Buffer
	code := Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", "--format", "sarif", oldRef, newRef}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1 (HIGH KB_TRAEFIK_V2_TO_V3), got code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "KB_TRAEFIK_V2_TO_V3") || !strings.Contains(out.String(), `"version": "2.1.0"`) {
		t.Fatalf("expected KB_TRAEFIK_V2_TO_V3 and SARIF 2.1.0 in diff output:\n%s", out.String())
	}
}
