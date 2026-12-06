package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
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
