package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faizaanp/dockflight/internal/config"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type m4ParsedSARIFLog struct {
	Schema  string `json:"$schema"`
	Version string `json:"version"`
	Runs    []struct {
		Tool struct {
			Driver struct {
				Name            string `json:"name"`
				InformationURI  string `json:"informationUri"`
				FullDescription struct {
					Text string `json:"text"`
				} `json:"fullDescription"`
				Rules []struct {
					ID               string `json:"id"`
					ShortDescription struct {
						Text string `json:"text"`
					} `json:"shortDescription"`
					HelpURI              string `json:"helpUri"`
					DefaultConfiguration struct {
						Level string `json:"level"`
					} `json:"defaultConfiguration"`
				} `json:"rules"`
			} `json:"driver"`
		} `json:"tool"`
		Results []struct {
			RuleID  string `json:"ruleId"`
			Level   string `json:"level"`
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
			Locations []struct {
				PhysicalLocation struct {
					ArtifactLocation struct {
						URI string `json:"uri"`
					} `json:"artifactLocation"`
				} `json:"physicalLocation"`
			} `json:"locations"`
		} `json:"results"`
	} `json:"runs"`
}

func TestM4AcceptanceRecursiveMultiStackAndSharedClient(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("LocalAppData", cacheDir)
	t.Setenv("XDG_CACHE_HOME", cacheDir)

	regHandler := registry.New()
	var mu sync.Mutex
	redisManifestGets := 0
	redisHeads := 0
	var decoyHits atomic.Int32
	var delayRedisGet atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/decoy/") {
			decoyHits.Add(1)
		}
		if strings.Contains(r.URL.Path, "/v2/library/redis/manifests/") {
			if r.Method == http.MethodHead {
				mu.Lock()
				redisHeads++
				mu.Unlock()
			} else if r.Method == http.MethodGet {
				if delayRedisGet.Load() {
					time.Sleep(25 * time.Millisecond)
				}
				mu.Lock()
				redisManifestGets++
				mu.Unlock()
			}
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	redis70 := pushImg(t, host, "library/redis:7.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{StopSignal: "SIGTERM"},
	})
	redis72 := pushImg(t, host, "library/redis:7.2", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{StopSignal: "SIGQUIT"},
	})
	immichV1 := pushImg(t, host, "immich-app/immich-server:1.110.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "1.110.0"}},
	})
	immichV2 := pushImg(t, host, "immich-app/immich-server:2.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "2.0.0"}},
	})
	traefikV2 := pushImg(t, host, "library/traefik:2.11.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "2.11.0"}},
	})
	traefikV3 := pushImg(t, host, "library/traefik:3.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "3.0.0"}},
	})

	// 1. Bare lockfile mode: nested stacks + unlocked stack skipped + .git/node_modules/.hidden decoys ignored + shared client
	rootDir := t.TempDir()
	immichDir := filepath.Join(rootDir, "immich")
	traefikDir := filepath.Join(rootDir, "traefik")
	unlockedDir := filepath.Join(rootDir, "unlocked")
	for _, d := range []string{
		immichDir,
		traefikDir,
		unlockedDir,
		filepath.Join(rootDir, ".git", "hooks"),
		filepath.Join(rootDir, "node_modules", "decoypkg"),
		filepath.Join(rootDir, ".hidden"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	immichCompose := filepath.Join(immichDir, "compose.yaml")
	traefikCompose := filepath.Join(traefikDir, "compose.yaml")
	unlockedCompose := filepath.Join(unlockedDir, "compose.yaml")

	if err := os.WriteFile(immichCompose, []byte("services:\n  server:\n    image: "+immichV1+"\n  redis:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(traefikCompose, []byte("services:\n  proxy:\n    image: "+traefikV2+"\n  redis:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unlockedCompose, []byte("services:\n  cache:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Decoy Compose files that MUST be ignored (with nonexistent image refs that would fail exit 3 if scanned)
	decoyYAML := "services:\n  bad:\n    image: " + host + "/decoy/nonexistent:999\n"
	for _, p := range []string{
		filepath.Join(rootDir, ".git", "hooks", "compose.yaml"),
		filepath.Join(rootDir, "node_modules", "decoypkg", "compose.yaml"),
		filepath.Join(rootDir, ".hidden", "compose.yaml"),
	} {
		if err := os.WriteFile(p, []byte(decoyYAML), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Lock immich and traefik (leave unlocked without dockflight.lock)
	for _, cf := range []string{immichCompose, traefikCompose} {
		var lOut, lErr bytes.Buffer
		if c := Run([]string{"lock", "-f", cf, "--platform", "linux/amd64", "--no-cache"}, &lOut, &lErr); c != 0 {
			t.Fatalf("lock %s failed: code=%d out=%q err=%q", cf, c, lOut.String(), lErr.String())
		}
	}

	// Update images in immich & traefik compose files
	if err := os.WriteFile(immichCompose, []byte("services:\n  server:\n    image: "+immichV2+"\n  redis:\n    image: "+redis72+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(traefikCompose, []byte("services:\n  proxy:\n    image: "+traefikV3+"\n  redis:\n    image: "+redis72+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	redisManifestGets = 0
	redisHeads = 0
	mu.Unlock()
	delayRedisGet.Store(true)

	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "--recursive", rootDir, "--platform", "linux/amd64", "--no-releases", "--format", "json"}, &out, &errBuf)
	delayRedisGet.Store(false)
	if code != 1 {
		t.Fatalf("expected --recursive bare lockfile check exit 1 (HIGH KB rules), got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	if decoyHits.Load() != 0 {
		t.Fatalf("expected 0 registry calls for ignored .git/node_modules/.hidden decoy stacks, got %d", decoyHits.Load())
	}
	if !strings.Contains(errBuf.String(), "note: stack unlocked: no dockflight.lock found; skipping") {
		t.Fatalf("expected stderr skip note for unlocked stack, got %q", errBuf.String())
	}

	mu.Lock()
	gotGets := redisManifestGets
	gotHeads := redisHeads
	mu.Unlock()
	// Shared *oci.Client (singleflight + content-addressed disk cache) must fetch each redis tag manifest at most once across both stacks.
	if gotGets > 2 {
		t.Fatalf("expected shared *oci.Client to perform <= 2 manifest GETs for redis:7.0 & redis:7.2 across 2 stacks, got %d (heads=%d)", gotGets, gotHeads)
	}

	var rep diff.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON from --recursive check: %v\n%s", err, out.String())
	}
	if rep.ComposePath != filepath.ToSlash(filepath.Clean(rootDir)) {
		t.Fatalf("rep.ComposePath = %q, want %q", rep.ComposePath, filepath.ToSlash(filepath.Clean(rootDir)))
	}
	if len(rep.Services) != 4 {
		t.Fatalf("expected 4 evaluated services across 2 locked stacks, got %d: %+v", len(rep.Services), rep.Services)
	}
	seenServices := map[string]string{}
	for _, s := range rep.Services {
		seenServices[s.Service] = s.ComposeFile
	}
	wantServices := map[string]string{
		"immich/redis":  "immich/compose.yaml",
		"immich/server": "immich/compose.yaml",
		"traefik/proxy": "traefik/compose.yaml",
		"traefik/redis": "traefik/compose.yaml",
	}
	for svc, wantCF := range wantServices {
		if gotCF, ok := seenServices[svc]; !ok || gotCF != wantCF {
			t.Fatalf("expected service %q with ComposeFile %q, got map %+v", svc, wantCF, seenServices)
		}
	}

	// 2. Bare --recursive check when ZERO stacks have dockflight.lock -> exit 3
	noLockRoot := t.TempDir()
	noLockStack := filepath.Join(noLockRoot, "app")
	if err := os.MkdirAll(noLockStack, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noLockStack, "compose.yaml"), []byte("services:\n  redis:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "--recursive", noLockRoot, "--platform", "linux/amd64", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "no dockflight.lock found in any discovered stack") {
		t.Fatalf("expected exit 3 when zero stacks have dockflight.lock, got code=%d stderr=%q", code, errBuf.String())
	}

	// 3. --recursive <dir> --latest across multiple stacks sharing redis:7.0 -> 7.2
	latestRoot := t.TempDir()
	lImmich := filepath.Join(latestRoot, "immich")
	lTraefik := filepath.Join(latestRoot, "traefik")
	for _, d := range []string{lImmich, lTraefik} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(lImmich, "compose.yaml"), []byte("services:\n  server:\n    image: "+immichV1+"\n  redis:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lTraefik, "compose.yaml"), []byte("services:\n  proxy:\n    image: "+traefikV2+"\n  redis:\n    image: "+redis70+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	redisManifestGets = 0
	mu.Unlock()
	delayRedisGet.Store(true)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "--recursive", latestRoot, "--latest", "--platform", "linux/amd64", "--no-releases", "--format", "json"}, &out, &errBuf)
	delayRedisGet.Store(false)
	if code != 1 {
		t.Fatalf("expected --recursive --latest exit 1 (KB rules), got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	mu.Lock()
	gotLatestGets := redisManifestGets
	mu.Unlock()
	if gotLatestGets > 2 {
		t.Fatalf("expected shared *oci.Client in --recursive --latest to do <= 2 redis manifest GETs, got %d", gotLatestGets)
	}
	var latestRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &latestRep); err != nil {
		t.Fatalf("invalid JSON from --recursive --latest: %v\n%s", err, out.String())
	}
	if len(latestRep.Services) != 4 {
		t.Fatalf("expected 4 services in --recursive --latest report, got %d", len(latestRep.Services))
	}

	// 4. --recursive flag validation & empty dir errors -> exit 3
	emptyDir := t.TempDir()
	// Also test dir containing only ignored .git/compose.yaml -> still empty discovery (exit 3)
	if err := os.MkdirAll(filepath.Join(emptyDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, ".git", "compose.yaml"), []byte(decoyYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	badCases := []struct {
		args    []string
		wantSub string
	}{
		{[]string{"check", "--recursive", ""}, "--recursive cannot be empty"},
		{[]string{"check", "--recursive", "   "}, "--recursive cannot be empty"},
		{[]string{"check", "--recursive", rootDir, "-f", immichCompose}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", rootDir, "--target", "server=" + immichV2}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", rootDir, "--base-file", immichCompose}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", rootDir, "--lockfile", filepath.Join(immichDir, "dockflight.lock")}, "--recursive cannot be combined"},
		{[]string{"check", "--recursive", emptyDir}, "no Compose files found"},
	}
	for _, tc := range badCases {
		out.Reset()
		errBuf.Reset()
		c := Run(tc.args, &out, &errBuf)
		if c != 3 || !strings.Contains(errBuf.String(), tc.wantSub) {
			t.Fatalf("args %v expected exit 3 containing %q, got code=%d stderr=%q", tc.args, tc.wantSub, c, errBuf.String())
		}
	}
}

func TestM4AcceptanceKnownBreaksKBCheckAndDiff(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	nc28 := pushImg(t, host, "library/nextcloud:28.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "28.0.0"}},
	})
	nc30 := pushImg(t, host, "library/nextcloud:30.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "30.0.0"}},
	})
	tr2 := pushImg(t, host, "library/traefik:2.11.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "2.11.0"}},
	})
	tr3 := pushImg(t, host, "library/traefik:3.0.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "3.0.0"}},
	})

	dir := t.TempDir()
	ncCompose := filepath.Join(dir, "nc-compose.yaml")
	trCompose := filepath.Join(dir, "tr-compose.yaml")
	if err := os.WriteFile(ncCompose, []byte("services:\n  cloud:\n    image: "+nc28+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trCompose, []byte("services:\n  proxy:\n    image: "+tr2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	assertKBFinding := func(rawJSON []byte, wantRule string, wantSev diff.Severity) {
		t.Helper()
		var rep diff.Report
		if err := json.Unmarshal(rawJSON, &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, string(rawJSON))
		}
		if len(rep.Services) != 1 {
			t.Fatalf("expected 1 service report, got %+v", rep.Services)
		}
		for _, f := range rep.Services[0].Findings {
			if f.RuleID == wantRule {
				if f.Severity != wantSev {
					t.Fatalf("rule %s severity = %s, want %s", wantRule, f.Severity, wantSev)
				}
				if f.DocsURL != diff.DocsURLFor(wantRule) {
					t.Fatalf("rule %s DocsURL = %q, want %q", wantRule, f.DocsURL, diff.DocsURLFor(wantRule))
				}
				return
			}
		}
		t.Fatalf("expected rule %s in findings: %+v", wantRule, rep.Services[0].Findings)
	}

	// 1. Nextcloud 28 -> 30 (CRITICAL KB_NEXTCLOUD_SKIPPED_MAJOR -> exit 2) via check and diff
	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", ncCompose, "--target", "cloud=" + nc30, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected check Nextcloud 28->30 exit 2, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	assertKBFinding(out.Bytes(), "KB_NEXTCLOUD_SKIPPED_MAJOR", diff.SeverityCritical)

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", "--format", "json", nc28, nc30}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected diff Nextcloud 28->30 exit 2, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	assertKBFinding(out.Bytes(), "KB_NEXTCLOUD_SKIPPED_MAJOR", diff.SeverityCritical)

	// 2. Traefik 2 -> 3 (HIGH KB_TRAEFIK_V2_TO_V3 -> exit 1) via check and diff
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", trCompose, "--target", "proxy=" + tr3, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected check Traefik 2->3 exit 1, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	assertKBFinding(out.Bytes(), "KB_TRAEFIK_V2_TO_V3", diff.SeverityHigh)

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", "--format", "json", tr2, tr3}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected diff Traefik 2->3 exit 1, got code=%d out=%s stderr=%q", code, out.String(), errBuf.String())
	}
	assertKBFinding(out.Bytes(), "KB_TRAEFIK_V2_TO_V3", diff.SeverityHigh)
}

func TestM4AcceptanceBaseOSShiftSuppressionsAndFooterAudit(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	workerBookworm := pushImg(t, host, "org/worker:1.0-bookworm", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "1.0-bookworm"}},
	})
	workerAlpine := pushImg(t, host, "org/worker:1.1-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{"org.opencontainers.image.version": "1.1-alpine"}},
	})
	debian12 := pushImg(t, host, "library/debian:12", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{
			"org.opencontainers.image.version":   "12",
			"org.opencontainers.image.base.name": "docker.io/library/debian:12",
		}},
	})
	alpine320 := pushImg(t, host, "library/alpine:3.20", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{Labels: map[string]string{
			"org.opencontainers.image.version":   "3.20",
			"org.opencontainers.image.base.name": "docker.io/library/alpine:3.20",
		}},
	})

	// 1. Standalone diff debian:12 -> alpine:3.20 emits BASE_OS_SHIFT
	var diffOut, diffErr bytes.Buffer
	diffCode := Run([]string{"diff", "--platform", "linux/amd64", "--no-cache", "--format", "json", debian12, alpine320}, &diffOut, &diffErr)
	if diffCode != 0 {
		t.Fatalf("expected diff debian:12->alpine:3.20 without --strict exit 0, got code=%d out=%s err=%q", diffCode, diffOut.String(), diffErr.String())
	}
	if !strings.Contains(diffOut.String(), "BASE_OS_SHIFT") {
		t.Fatalf("expected BASE_OS_SHIFT in diff output:\n%s", diffOut.String())
	}

	// 2. Single-stack BASE_OS_SHIFT (MEDIUM with explicit command:) -> --strict exit 1 -> suppressed via .dockflight.yml -> exit 0 + footer note
	dir := t.TempDir()
	cFile := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(cFile, []byte("services:\n  worker:\n    image: "+workerBookworm+"\n    command: [\"./run.sh\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := Run([]string{"check", "-f", cFile, "--target", "worker=" + workerAlpine, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected --strict exit 1 on MEDIUM BASE_OS_SHIFT before suppression, got code=%d out=%s err=%q", code, out.String(), errBuf.String())
	}
	var unsuppressedRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &unsuppressedRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(unsuppressedRep.Services) != 1 || len(unsuppressedRep.Services[0].Findings) != 1 ||
		unsuppressedRep.Services[0].Findings[0].RuleID != "BASE_OS_SHIFT" ||
		unsuppressedRep.Services[0].Findings[0].Severity != diff.SeverityMedium {
		t.Fatalf("expected single MEDIUM BASE_OS_SHIFT finding, got %+v", unsuppressedRep.Services)
	}

	ignorePath := filepath.Join(dir, config.DefaultIgnoreFileName)
	if err := os.WriteFile(ignorePath, []byte("ignore:\n  - service: worker\n    rule: BASE_OS_SHIFT\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", cFile, "--target", "worker=" + workerAlpine, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected --strict exit 0 after .dockflight.yml suppresses BASE_OS_SHIFT, got code=%d out=%s err=%q", code, out.String(), errBuf.String())
	}
	var suppressedRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &suppressedRep); err != nil {
		t.Fatalf("invalid json after suppression: %v", err)
	}
	wantFooter := diff.MandatoryFooter + "\n(1 finding(s) suppressed via .dockflight.yml: worker:BASE_OS_SHIFT[MEDIUM])"
	if suppressedRep.Footer != wantFooter {
		t.Fatalf("footer = %q, want %q", suppressedRep.Footer, wantFooter)
	}
	if len(suppressedRep.Suppressed) != 1 || suppressedRep.Suppressed[0].RuleID != "BASE_OS_SHIFT" || suppressedRep.Suppressed[0].Severity != diff.SeverityMedium {
		t.Fatalf("expected structured suppressed audit entry, got %+v", suppressedRep.Suppressed)
	}
	if len(suppressedRep.Services) != 1 || len(suppressedRep.Services[0].Findings) != 0 {
		t.Fatalf("expected worker service preserved with 0 findings, got %+v", suppressedRep.Services)
	}

	// Verify table and markdown also emit suppression footer alongside MandatoryFooter
	footerLines := strings.Split(strings.TrimSpace(diff.MandatoryFooter), "\n")
	for _, fmtName := range []string{"table", "markdown"} {
		out.Reset()
		errBuf.Reset()
		c := Run([]string{"check", "-f", cFile, "--target", "worker=" + workerAlpine, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", fmtName}, &out, &errBuf)
		if c != 0 {
			t.Fatalf("format %s expected exit 0 after suppression, got %d", fmtName, c)
		}
		outStr := out.String()
		for _, line := range footerLines {
			if !strings.Contains(outStr, line) {
				t.Fatalf("format %s missing MandatoryFooter line %q:\n%s", fmtName, line, outStr)
			}
		}
		if !strings.Contains(outStr, "(1 finding(s) suppressed via .dockflight.yml: worker:BASE_OS_SHIFT[MEDIUM])") {
			t.Fatalf("format %s missing suppression audit:\n%s", fmtName, outStr)
		}
	}

	// 3. Stack-local vs root .dockflight.yml in --recursive mode
	webV1 := pushImg(t, host, "org/web:1.0", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{ExposedPorts: map[string]struct{}{"80/tcp": {}}},
	})
	webV2 := pushImg(t, host, "org/web:1.1", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{ExposedPorts: map[string]struct{}{"8080/tcp": {}}},
	})

	recDir := t.TempDir()
	alphaDir := filepath.Join(recDir, "alpha")
	betaDir := filepath.Join(recDir, "beta")
	for _, d := range []string{alphaDir, betaDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	alphaCompose := filepath.Join(alphaDir, "compose.yaml")
	betaCompose := filepath.Join(betaDir, "compose.yaml")
	writeWebCompose := func(p, img string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("services:\n  web:\n    image: "+img+"\n    ports:\n      - \"8080:80\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeWebCompose(alphaCompose, webV1)
	writeWebCompose(betaCompose, webV1)
	for _, cf := range []string{alphaCompose, betaCompose} {
		var lOut, lErr bytes.Buffer
		if c := Run([]string{"lock", "-f", cf, "--platform", "linux/amd64", "--no-cache"}, &lOut, &lErr); c != 0 {
			t.Fatalf("lock %s failed: %d %s", cf, c, lErr.String())
		}
	}
	writeWebCompose(alphaCompose, webV2)
	writeWebCompose(betaCompose, webV2)

	// Stack-local beta/.dockflight.yml with `service: web` suppresses ONLY beta/web (never alpha/web)
	if err := os.WriteFile(filepath.Join(betaDir, config.DefaultIgnoreFileName), []byte("ignore:\n  - service: web\n    rule: EXPOSED_PORT_CHANGED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "--recursive", recDir, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1 because alpha/web is NOT suppressed by beta/.dockflight.yml, got code=%d out=%s err=%q", code, out.String(), errBuf.String())
	}
	var partialRep diff.Report
	if err := json.Unmarshal(out.Bytes(), &partialRep); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if !strings.Contains(partialRep.Footer, "(1 finding(s) suppressed via .dockflight.yml: beta/web:EXPOSED_PORT_CHANGED[MEDIUM])") {
		t.Fatalf("expected 1 suppressed finding in footer, got %q", partialRep.Footer)
	}
	for _, s := range partialRep.Services {
		switch s.Service {
		case "beta/web":
			if len(s.Findings) != 0 {
				t.Fatalf("expected beta/web suppressed to 0 findings, got %+v", s.Findings)
			}
		case "alpha/web":
			if len(s.Findings) == 0 || s.Findings[0].RuleID != "EXPOSED_PORT_CHANGED" {
				t.Fatalf("expected alpha/web NOT suppressed by beta/.dockflight.yml, got %+v", s.Findings)
			}
		default:
			t.Fatalf("unexpected service %q", s.Service)
		}
	}

	// Root .dockflight.yml with `service: alpha/web` suppresses alpha/web too -> total 2 suppressed, exit 0
	if err := os.WriteFile(filepath.Join(recDir, config.DefaultIgnoreFileName), []byte("ignore:\n  - service: alpha/web\n    rule: EXPOSED_PORT_CHANGED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "--recursive", recDir, "--strict", "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 once both stack-local and root .dockflight.yml suppress web services, got code=%d out=%s err=%q", code, out.String(), errBuf.String())
	}
	var fullSuppressed diff.Report
	if err := json.Unmarshal(out.Bytes(), &fullSuppressed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if !strings.Contains(fullSuppressed.Footer, "(2 finding(s) suppressed via .dockflight.yml:") {
		t.Fatalf("expected 2 suppressed findings in footer, got %q", fullSuppressed.Footer)
	}

	// 4. Malformed .dockflight.yml fails closed with exit 3 (even with zero changed pairs and in --recursive mode)
	badDir := t.TempDir()
	badCompose := filepath.Join(badDir, "compose.yaml")
	if err := os.WriteFile(badCompose, []byte("services:\n  web:\n    image: "+webV1+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, config.DefaultIgnoreFileName), []byte("ignore:\n  - [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", badCompose, "--base-file", badCompose, "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "error:") {
		t.Fatalf("expected malformed .dockflight.yml YAML to fail closed with exit 3, got code=%d stderr=%q", code, errBuf.String())
	}

	// Empty rule entry (both service and rule blank) -> exit 3
	if err := os.WriteFile(filepath.Join(badDir, config.DefaultIgnoreFileName), []byte("ignore:\n  - {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "-f", badCompose, "--base-file", badCompose, "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "must specify rule") {
		t.Fatalf("expected empty ignore rule to fail closed with exit 3, got code=%d stderr=%q", code, errBuf.String())
	}

	// Malformed stack-local .dockflight.yml under --recursive -> exit 3
	if err := os.WriteFile(filepath.Join(alphaDir, config.DefaultIgnoreFileName), []byte("ignore:\n  - {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"check", "--recursive", recDir, "--platform", "linux/amd64", "--no-cache", "--no-releases"}, &out, &errBuf)
	if code != 3 || !strings.Contains(errBuf.String(), "must specify rule") {
		t.Fatalf("expected malformed stack-local .dockflight.yml in --recursive to fail closed with exit 3, got code=%d stderr=%q", code, errBuf.String())
	}
}

func TestM4AcceptanceSARIFOutputAndSecretSafety(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	oldRef := pushImg(t, host, "org/db:17-bookworm", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:        []string{"PGDATA=/var/lib/postgresql/data"},
			Volumes:    map[string]struct{}{"/var/lib/postgresql/data": {}},
			Entrypoint: []string{"docker-entrypoint.sh"},
			StopSignal: "SIGTERM",
		},
	})
	newRef := pushImg(t, host, "org/db:18-alpine", v1.ConfigFile{
		OS: "linux", Architecture: "amd64",
		Config: v1.Config{
			Env:        []string{"PGDATA=/var/lib/postgresql/18/docker"},
			Volumes:    map[string]struct{}{"/var/lib/postgresql": {}},
			Entrypoint: []string{"/usr/local/bin/docker-entrypoint.sh"},
			StopSignal: "SIGINT",
		},
	})

	dir := t.TempDir()
	dotEnvSecret := "SARIF_DOTENV_SECRET_991122"
	envSecret := "SARIF_ENV_SECRET_334455"
	envFileSecret := "SARIF_ENVFILE_SECRET_667788"

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_PASS="+dotEnvSecret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets.env"), []byte("API_TOKEN="+envFileSecret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cFile := filepath.Join(dir, "compose.yaml")
	composeYAML := "services:\n" +
		"  db:\n" +
		"    image: " + oldRef + "\n" +
		"    environment:\n" +
		"      POSTGRES_PASSWORD: " + envSecret + "\n" +
		"    env_file:\n" +
		"      - secrets.env\n" +
		"    command: [\"postgres\", \"--pass=${DB_PASS}\"]\n" +
		"    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n" +
		"volumes:\n" +
		"  pgdata:\n"
	if err := os.WriteFile(cFile, []byte(composeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	// Suppress STOPSIGNAL_CHANGED (INFO) via .dockflight.yml, leaving CRITICAL, HIGH, MEDIUM, and INFO findings active
	if err := os.WriteFile(filepath.Join(dir, config.DefaultIgnoreFileName), []byte("ignore:\n  - service: db\n    rule: STOPSIGNAL_CHANGED\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"check", "-f", cFile, "--target", "db=" + newRef,
		"--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "sarif",
	}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2 (CRITICAL DATA_PATH_OUTSIDE_MOUNT), got code=%d out=%s stderr=%q", code, stdout.String(), stderr.String())
	}

	raw := stdout.String()
	combined := raw + stderr.String()
	for _, secret := range []string{dotEnvSecret, envSecret, envFileSecret} {
		if strings.Contains(combined, secret) {
			t.Fatalf("CRITICAL SECURITY BUG: secret %q leaked into SARIF output/stderr!\n%s", secret, combined)
		}
	}
	if strings.Contains(raw, `\u003e`) || strings.Contains(raw, `\u003c`) || strings.Contains(raw, `\u0026`) {
		t.Fatalf("SARIF JSON unexpectedly HTML-escaped characters:\n%s", raw)
	}

	var doc m4ParsedSARIFLog
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("invalid SARIF JSON: %v\n%s", err, raw)
	}
	if doc.Schema != "https://json.schemastore.org/sarif-2.1.0.json" {
		t.Fatalf("$schema = %q", doc.Schema)
	}
	if doc.Version != "2.1.0" {
		t.Fatalf("version = %q, want 2.1.0", doc.Version)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("len(runs) = %d, want 1", len(doc.Runs))
	}

	driver := doc.Runs[0].Tool.Driver
	if driver.Name != "dockflight" || driver.InformationURI != "https://github.com/faizaanp/dockflight" {
		t.Fatalf("unexpected driver metadata: %+v", driver)
	}
	if !strings.Contains(driver.FullDescription.Text, diff.MandatoryFooter) {
		t.Fatalf("driver.fullDescription.text missing MandatoryFooter: %q", driver.FullDescription.Text)
	}
	if !strings.Contains(driver.FullDescription.Text, "(1 finding(s) suppressed via .dockflight.yml: db:STOPSIGNAL_CHANGED[INFO])") {
		t.Fatalf("driver.fullDescription.text missing suppression count: %q", driver.FullDescription.Text)
	}
	if len(driver.Rules) == 0 {
		t.Fatal("expected non-empty tool.driver.rules")
	}
	for _, r := range driver.Rules {
		if r.ID == "" || r.ShortDescription.Text == "" || r.HelpURI != diff.DocsURLFor(r.ID) {
			t.Fatalf("invalid SARIF rule descriptor: %+v", r)
		}
	}

	wantLevels := map[string]string{
		"DATA_PATH_OUTSIDE_MOUNT": "error",   // CRITICAL
		"ENTRYPOINT_CHANGED":      "error",   // HIGH
		"BASE_OS_SHIFT":           "warning", // MEDIUM
		"MAJOR_VERSION_BUMP":      "note",    // INFO
	}
	seenResults := map[string]bool{}
	for _, res := range doc.Runs[0].Results {
		if res.RuleID == "STOPSIGNAL_CHANGED" {
			t.Fatalf("expected STOPSIGNAL_CHANGED suppressed from SARIF results")
		}
		seenResults[res.RuleID] = true
		if wantLvl, ok := wantLevels[res.RuleID]; ok && res.Level != wantLvl {
			t.Errorf("result %s level = %q, want %q", res.RuleID, res.Level, wantLvl)
		}
		if !strings.HasPrefix(res.Message.Text, "[db] ") {
			t.Errorf("result %s message missing [db] prefix: %q", res.RuleID, res.Message.Text)
		}
		if len(res.Locations) != 1 {
			t.Fatalf("result %s missing locations: %+v", res.RuleID, res.Locations)
		}
		uri := res.Locations[0].PhysicalLocation.ArtifactLocation.URI
		if strings.Contains(uri, "\\") || !strings.HasSuffix(uri, "compose.yaml") {
			t.Errorf("result %s artifactLocation.uri = %q, want forward-slash compose.yaml path", res.RuleID, uri)
		}
	}
	for ruleID := range wantLevels {
		if !seenResults[ruleID] {
			t.Fatalf("expected SARIF result for %s, got %+v", ruleID, doc.Runs[0].Results)
		}
	}

	// Verify --recursive --format sarif emits stack-relative forward-slash artifactLocation.uri and [stack/svc] prefix
	recDir := t.TempDir()
	stackDir := filepath.Join(recDir, "media")
	if err := os.MkdirAll(stackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stackCompose := filepath.Join(stackDir, "compose.yaml")
	if err := os.WriteFile(stackCompose, []byte("services:\n  app:\n    image: "+oldRef+"\n    command: [\"./run.sh\"]\n    volumes:\n      - data:/var/lib/postgresql/data\nvolumes:\n  data:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var lOut, lErr bytes.Buffer
	if c := Run([]string{"lock", "-f", stackCompose, "--platform", "linux/amd64", "--no-cache"}, &lOut, &lErr); c != 0 {
		t.Fatalf("lock failed: %d %s", c, lErr.String())
	}
	if err := os.WriteFile(stackCompose, []byte("services:\n  app:\n    image: "+newRef+"\n    command: [\"./run.sh\"]\n    volumes:\n      - data:/var/lib/postgresql/data\nvolumes:\n  data:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"check", "--recursive", recDir, "--platform", "linux/amd64", "--no-cache", "--no-releases", "--format", "sarif"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("expected --recursive sarif exit 2, got code=%d out=%s stderr=%q", code, stdout.String(), stderr.String())
	}
	var recSARIF m4ParsedSARIFLog
	if err := json.Unmarshal(stdout.Bytes(), &recSARIF); err != nil {
		t.Fatalf("invalid recursive SARIF JSON: %v\n%s", err, stdout.String())
	}
	if len(recSARIF.Runs) != 1 || len(recSARIF.Runs[0].Results) == 0 {
		t.Fatalf("expected non-empty recursive SARIF results: %+v", recSARIF)
	}
	for _, res := range recSARIF.Runs[0].Results {
		if !strings.HasPrefix(res.Message.Text, "[media/app] ") {
			t.Errorf("expected [media/app] prefix in recursive SARIF message, got %q", res.Message.Text)
		}
		gotURI := res.Locations[0].PhysicalLocation.ArtifactLocation.URI
		if gotURI != "media/compose.yaml" {
			t.Errorf("recursive SARIF artifactLocation.uri = %q, want %q", gotURI, "media/compose.yaml")
		}
	}
}
