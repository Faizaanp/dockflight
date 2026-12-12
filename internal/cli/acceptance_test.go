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
	"github.com/faizaanp/dockflight/internal/releases"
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

	// 1. Bare `dockflight check` in a Compose directory without dockflight.lock -> exit 3 with v0.3 guidance
	bareDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(bareDir, "compose.yaml"), []byte("services:\n  web:\n    image: nginx:1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var bareOut, bareErr bytes.Buffer
	bareCmd := exec.Command(binPath, "check")
	bareCmd.Dir = bareDir
	bareCmd.Stdout = &bareOut
	bareCmd.Stderr = &bareErr
	err := bareCmd.Run()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("expected bare `dockflight check` exit 3, got err=%v stdout=%q stderr=%q", err, bareOut.String(), bareErr.String())
	}
	wantHint := "no dockflight.lock found; run 'dockflight lock', pass --daemon, or specify --target, --base-file, --git-base, or --latest"
	if !strings.Contains(bareErr.String(), wantHint) {
		t.Fatalf("expected exact v0.3 hint %q on stderr, got %q", wantHint, bareErr.String())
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

func TestM2AcceptanceReleaseNotesAdvisoryFormatsAndSecretSafety(t *testing.T) {
	tokenSecret := "ghp_M2_ACCEPTANCE_SECRET_9988776655"
	t.Setenv("GITHUB_TOKEN", tokenSecret)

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
	infoRef := pushImg(t, host, "org/proxy:v3.0.1", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Labels: map[string]string{
				"org.opencontainers.image.source": "https://github.com/traefik/traefik",
			},
		},
	})

	var ghHits atomic.Int32
	var sawAuthHeader atomic.Bool
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+tokenSecret {
			sawAuthHeader.Store(true)
		}
		if r.URL.Path != "/repos/traefik/traefik/releases" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name":   "v3.0.1",
				"html_url":   "https://github.com/traefik/traefik/releases/tag/v3.0.1",
				"body":       "Breaking change: default TLS cipher order updated.",
				"draft":      false,
				"prerelease": false,
			},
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

	footerLines := strings.Split(strings.TrimSpace(diff.MandatoryFooter), "\n")
	if len(footerLines) == 0 {
		t.Fatal("MandatoryFooter must not be empty")
	}

	// 1. Verify RELEASE_NOTES_ADVISORY across table, json, markdown outputs
	for _, format := range []string{"table", "json", "markdown"} {
		t.Run("format_"+format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run([]string{
				"check", "-f", cFile, "--target", "proxy=" + newRef,
				"--platform", "linux/amd64", "--no-cache", "--format", format,
			}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("format %s expected exit 0 on MEDIUM advisory without --strict, got code=%d stdout=%s stderr=%s", format, code, stdout.String(), stderr.String())
			}

			outStr := stdout.String()
			combined := outStr + stderr.String()
			if strings.Contains(combined, tokenSecret) {
				t.Fatalf("CRITICAL SECURITY BUG: GITHUB_TOKEN leaked into %s output!\n%s", format, combined)
			}
			if !strings.Contains(outStr, "RELEASE_NOTES_ADVISORY") {
				t.Fatalf("expected RELEASE_NOTES_ADVISORY in %s output:\n%s", format, outStr)
			}
			if !strings.Contains(outStr, diff.DocsURLFor("RELEASE_NOTES_ADVISORY")) {
				t.Fatalf("expected DocsURL for RELEASE_NOTES_ADVISORY in %s output:\n%s", format, outStr)
			}

			switch format {
			case "json":
				var rep diff.Report
				if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
					t.Fatalf("invalid json output: %v\n%s", err, outStr)
				}
				if rep.Footer != diff.MandatoryFooter {
					t.Fatalf("json footer mismatch: got %q want %q", rep.Footer, diff.MandatoryFooter)
				}
				var sawMedium bool
				for _, f := range rep.Services[0].Findings {
					if f.RuleID == "RELEASE_NOTES_ADVISORY" && f.Severity == diff.SeverityMedium {
						sawMedium = true
					}
				}
				if !sawMedium {
					t.Fatalf("expected MEDIUM RELEASE_NOTES_ADVISORY in json report: %+v", rep.Services[0].Findings)
				}
			case "table":
				if !strings.Contains(outStr, strings.TrimSpace(diff.MandatoryFooter)) {
					t.Fatalf("expected verbatim MandatoryFooter in table output:\n%s", outStr)
				}
			case "markdown":
				for _, line := range footerLines {
					if !strings.Contains(outStr, line) {
						t.Fatalf("expected MandatoryFooter line %q in markdown output:\n%s", line, outStr)
					}
				}
			}
		})
	}

	if !sawAuthHeader.Load() {
		t.Fatal("expected mock GitHub API server to receive Bearer GITHUB_TOKEN Authorization header")
	}

	// 2. Advisory INFO finding (breaking keyword without env/mount mention) exits 0 even under --strict
	var outInfo, errInfo bytes.Buffer
	codeInfo := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + infoRef,
		"--strict", "--platform", "linux/amd64", "--no-cache", "--format", "json",
	}, &outInfo, &errInfo)
	if codeInfo != 0 {
		t.Fatalf("expected INFO RELEASE_NOTES_ADVISORY with --strict to exit 0, got code=%d out=%s err=%s", codeInfo, outInfo.String(), errInfo.String())
	}
	var repInfo diff.Report
	if err := json.Unmarshal(outInfo.Bytes(), &repInfo); err != nil {
		t.Fatalf("invalid json output for INFO case: %v\n%s", err, outInfo.String())
	}
	var sawInfo bool
	for _, f := range repInfo.Services[0].Findings {
		if f.RuleID == "RELEASE_NOTES_ADVISORY" {
			if f.Severity != diff.SeverityInfo {
				t.Fatalf("expected INFO RELEASE_NOTES_ADVISORY for v3.0.1, got %s", f.Severity)
			}
			sawInfo = true
		}
	}
	if !sawInfo {
		t.Fatalf("expected INFO RELEASE_NOTES_ADVISORY in findings, got %+v", repInfo.Services[0].Findings)
	}

	// 3. --no-releases suppresses RELEASE_NOTES_ADVISORY and skips all GitHub API requests
	hitsBefore := ghHits.Load()
	var outNoRel, errNoRel bytes.Buffer
	codeNoRel := Run([]string{
		"check", "-f", cFile, "--target", "proxy=" + newRef,
		"--no-releases", "--strict", "--platform", "linux/amd64", "--no-cache", "--format", "markdown",
	}, &outNoRel, &errNoRel)
	if codeNoRel != 0 {
		t.Fatalf("expected exit 0 with --no-releases --strict, got code=%d out=%s err=%s", codeNoRel, outNoRel.String(), errNoRel.String())
	}
	if strings.Contains(outNoRel.String(), "RELEASE_NOTES_ADVISORY") {
		t.Fatalf("expected RELEASE_NOTES_ADVISORY suppressed with --no-releases:\n%s", outNoRel.String())
	}
	if ghHits.Load() != hitsBefore {
		t.Fatalf("expected 0 GitHub API requests with --no-releases, got %d", ghHits.Load()-hitsBefore)
	}
}

func TestM2AcceptanceRepositoryArtifactsAndInvariants(t *testing.T) {
	root := filepath.Join("..", "..")

	readRepoFile := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("expected %s to exist and be readable: %v", rel, err)
		}
		return string(b)
	}

	// 1. Rule documentation: docs/rules/RELEASE_NOTES_ADVISORY.md
	ruleDoc := readRepoFile(filepath.Join("docs", "rules", "RELEASE_NOTES_ADVISORY.md"))
	for _, req := range []string{"RELEASE_NOTES_ADVISORY", "MEDIUM", "INFO", "--no-releases", "Scope note"} {
		if !strings.Contains(ruleDoc, req) {
			t.Errorf("docs/rules/RELEASE_NOTES_ADVISORY.md missing required content %q", req)
		}
	}
	for _, forbidden := range []string{"safe to update", "prevents all broken updates"} {
		if strings.Contains(strings.ToLower(ruleDoc), forbidden) {
			t.Errorf("docs/rules/RELEASE_NOTES_ADVISORY.md violates scope honesty invariant by containing %q", forbidden)
		}
	}

	// 2. Composite GitHub Action: action.yml
	actionYML := readRepoFile("action.yml")
	for _, req := range []string{
		"using: \"composite\"",
		"git fetch --no-tags --depth=1 origin",
		"--git-base",
		"Checked by",
		"dockflight-sticky-comment",
		"steps.run_check.outputs.exit_code",
	} {
		if !strings.Contains(actionYML, req) {
			t.Errorf("action.yml missing required step/marker %q", req)
		}
	}
	for _, forbidden := range []string{"safe to update", "prevents all broken updates"} {
		if strings.Contains(strings.ToLower(actionYML), forbidden) {
			t.Errorf("action.yml violates scope honesty invariant by containing %q", forbidden)
		}
	}

	// 3. Action smoke workflow: .github/workflows/action-smoke.yml
	smokeYML := readRepoFile(filepath.Join(".github", "workflows", "action-smoke.yml"))
	for _, req := range []string{"uses: ./", "testdata/compose/noop.yml"} {
		if !strings.Contains(smokeYML, req) {
			t.Errorf(".github/workflows/action-smoke.yml missing required entry %q", req)
		}
	}

	// 4. Demo tape: demo/postgres18.tape
	tape := readRepoFile(filepath.Join("demo", "postgres18.tape"))
	if !strings.Contains(tape, "docs/assets/demo.gif") {
		t.Errorf("demo/postgres18.tape missing Output docs/assets/demo.gif")
	}

	// 5. Public launch README.md + scope honesty invariant
	readme := readRepoFile("README.md")
	for _, req := range []string{
		"docs/assets/demo.gif",
		"--no-releases",
		"RELEASE_NOTES_ADVISORY",
		"Checked:",
		"Not checked:",
	} {
		if !strings.Contains(readme, req) {
			t.Errorf("README.md missing required launch content %q", req)
		}
	}
	for _, forbidden := range []string{"safe to update", "prevents all broken updates"} {
		if strings.Contains(strings.ToLower(readme), forbidden) {
			t.Errorf("README.md violates scope honesty invariant by containing %q", forbidden)
		}
	}
}
