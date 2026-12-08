package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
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

	// 1. Bare `dockflight check` with no target/base -> exits 3 with exact hint
	var outBare, errBare bytes.Buffer
	codeBare := Run([]string{"check", "-f", cFile}, &outBare, &errBare)
	wantBare := "specify --target, --base-file, or --git-base (lockfile/daemon support in v0.3)"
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

	oldRef := pushImg(t, host, "traefik:v2.11.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})
	newRef := pushImg(t, host, "traefik:v3.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})
	armOnlyRef := pushImg(t, host, "traefik:v3.0.0-arm", v1.ConfigFile{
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
