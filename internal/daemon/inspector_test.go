package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

func TestCLIInspectorDockerInspectParsing(t *testing.T) {
	sample := `[
	  {
	    "Id": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	    "RepoDigests": [
	      "mirror.example.com/other/postgres@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	      "postgres@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	    ],
	    "Os": "linux",
	    "Architecture": "arm64",
	    "Variant": "v8",
	    "Config": {
	      "User": "999:999",
	      "Env": [
	        "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	        "PGDATA=/var/lib/postgresql/data"
	      ],
	      "Entrypoint": ["docker-entrypoint.sh"],
	      "Cmd": ["postgres", "-c", "max_connections=200"],
	      "Volumes": {"/var/lib/postgresql/data": {}},
	      "ExposedPorts": {"5432/tcp": {}, "8080": {}},
	      "WorkingDir": "/var/lib/postgresql",
	      "StopSignal": "SIGINT",
	      "Labels": {"org.opencontainers.image.source": "https://github.com/docker-library/postgres"},
	      "Healthcheck": {
	        "Test": ["CMD-SHELL", "pg_isready -U postgres"],
	        "Interval": 10000000000,
	        "Timeout": 5000000000,
	        "StartPeriod": 30000000000,
	        "Retries": 3
	      }
	    }
	  }
	]`

	var gotBin string
	var gotArgs []string
	runner := func(_ context.Context, bin string, args ...string) ([]byte, error) {
		gotBin = bin
		gotArgs = append([]string(nil), args...)
		return []byte(sample), nil
	}

	insp := NewCLIInspector("docker", runner)
	target := diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"}
	snap, err := insp.InspectLocalImage(context.Background(), "postgres:17", target)
	if err != nil {
		t.Fatalf("InspectLocalImage returned unexpected error: %v", err)
	}

	if gotBin != "docker" {
		t.Fatalf("expected bin 'docker', got %q", gotBin)
	}
	wantArgs := []string{"image", "inspect", "--", "postgres:17"}
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("expected args %v, got %v", wantArgs, gotArgs)
	}
	for idx := range wantArgs {
		if gotArgs[idx] != wantArgs[idx] {
			t.Fatalf("arg[%d]: want %q, got %q", idx, wantArgs[idx], gotArgs[idx])
		}
	}

	if snap.Source != "daemon" {
		t.Fatalf("expected Source 'daemon', got %q", snap.Source)
	}
	if snap.ManifestDigest != "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected ManifestDigest: %q", snap.ManifestDigest)
	}
	if snap.IndexDigest != "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("expected RepoDigests to prefer matching repo digest, got %q", snap.IndexDigest)
	}
	if !snap.PlatformSupported {
		t.Fatalf("expected PlatformSupported=true for matching linux/arm64/v8")
	}
	if snap.OS != "linux" || snap.Architecture != "arm64" || snap.Variant != "v8" {
		t.Fatalf("unexpected platform fields: %s/%s/%s", snap.OS, snap.Architecture, snap.Variant)
	}
	if len(snap.AvailablePlatforms) != 1 || snap.AvailablePlatforms[0] != target {
		t.Fatalf("unexpected AvailablePlatforms: %+v", snap.AvailablePlatforms)
	}
	if snap.User != "999:999" {
		t.Fatalf("expected User '999:999', got %q", snap.User)
	}
	if snap.Env["PGDATA"] != "/var/lib/postgresql/data" {
		t.Fatalf("expected PGDATA env, got %+v", snap.Env)
	}
	if len(snap.Entrypoint) != 1 || snap.Entrypoint[0] != "docker-entrypoint.sh" {
		t.Fatalf("unexpected Entrypoint: %v", snap.Entrypoint)
	}
	if len(snap.Cmd) != 3 || snap.Cmd[0] != "postgres" {
		t.Fatalf("unexpected Cmd: %v", snap.Cmd)
	}
	if !snap.Volumes["/var/lib/postgresql/data"] {
		t.Fatalf("expected volume /var/lib/postgresql/data, got %+v", snap.Volumes)
	}
	if !snap.ExposedPorts["5432/tcp"] || !snap.ExposedPorts["8080/tcp"] {
		t.Fatalf("unexpected ExposedPorts: %+v", snap.ExposedPorts)
	}
	if snap.WorkingDir != "/var/lib/postgresql" {
		t.Fatalf("expected WorkingDir '/var/lib/postgresql', got %q", snap.WorkingDir)
	}
	if snap.StopSignal != "SIGINT" {
		t.Fatalf("expected StopSignal 'SIGINT', got %q", snap.StopSignal)
	}
	if snap.Healthcheck == nil || snap.Healthcheck.Retries != 3 || len(snap.Healthcheck.Test) != 2 || snap.Healthcheck.IntervalNS != 10000000000 {
		t.Fatalf("unexpected Healthcheck: %+v", snap.Healthcheck)
	}
	if snap.Labels["org.opencontainers.image.source"] != "https://github.com/docker-library/postgres" {
		t.Fatalf("unexpected Labels: %+v", snap.Labels)
	}
}

func TestCLIInspectorRepoDigestFallbackToFirstEntry(t *testing.T) {
	sample := `[{
	  "Id": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
	  "RepoDigests": ["upstream.example.io/team/app@sha256:2222222222222222222222222222222222222222222222222222222222222222"],
	  "Os": "linux",
	  "Architecture": "amd64",
	  "Config": {}
	}]`

	insp := NewCLIInspector("docker", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(sample), nil
	})

	snap, err := insp.InspectLocalImage(context.Background(), "local-alias:dev", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap.IndexDigest != "sha256:2222222222222222222222222222222222222222222222222222222222222222" {
		t.Fatalf("expected fallback to first RepoDigests entry, got %q", snap.IndexDigest)
	}
}

func TestCLIInspectorPodmanCompatibility(t *testing.T) {
	// Podman emits:
	// - 64-hex Id without "sha256:" prefix
	// - empty/null RepoDigests with top-level Digest
	// - top-level HealthCheck (capital C) when Config.Healthcheck is nil
	sample := `[{
	  "Id": "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	  "Digest": "sha256:9999999999999999999999999999999999999999999999999999999999999999",
	  "RepoDigests": null,
	  "Os": "linux",
	  "Architecture": "amd64",
	  "Config": {
	    "User": "1000",
	    "Env": ["APP_ENV=prod"]
	  },
	  "HealthCheck": {
	    "Test": ["CMD", "curl", "-f", "http://localhost:8080/healthz"],
	    "Interval": 30000000000,
	    "Timeout": 2000000000,
	    "Retries": 5
	  }
	}]`

	insp := NewCLIInspector("podman", func(_ context.Context, bin string, _ ...string) ([]byte, error) {
		if bin != "podman" {
			return nil, fmt.Errorf("expected podman bin, got %q", bin)
		}
		return []byte(sample), nil
	})

	snap, err := insp.InspectLocalImage(context.Background(), "ghcr.io/example/app:latest", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if snap.Source != "daemon" {
		t.Fatalf("expected Source 'daemon', got %q", snap.Source)
	}
	wantID := "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	if snap.ManifestDigest != wantID {
		t.Fatalf("expected normalized ManifestDigest %q, got %q", wantID, snap.ManifestDigest)
	}
	if snap.IndexDigest != "sha256:9999999999999999999999999999999999999999999999999999999999999999" {
		t.Fatalf("expected top-level Digest fallback, got %q", snap.IndexDigest)
	}
	if snap.Healthcheck == nil {
		t.Fatalf("expected Healthcheck populated from top-level HealthCheck")
	}
	if len(snap.Healthcheck.Test) != 4 || snap.Healthcheck.Test[1] != "curl" || snap.Healthcheck.Retries != 5 {
		t.Fatalf("unexpected Healthcheck: %+v", snap.Healthcheck)
	}
}

func TestCLIInspectorPodmanConfigHealthcheckTakesPrecedence(t *testing.T) {
	sample := `[{
	  "Id": "sha256:1234",
	  "RepoDigests": [],
	  "Digest": "sha256:5678",
	  "Os": "linux",
	  "Architecture": "amd64",
	  "Config": {
	    "Healthcheck": {"Test": ["NONE"]}
	  },
	  "HealthCheck": {"Test": ["CMD", "true"]}
	}]`

	insp := NewCLIInspector("podman", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(sample), nil
	})
	snap, err := insp.InspectLocalImage(context.Background(), "app:1", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap.Healthcheck == nil || !snap.Healthcheck.Disabled {
		t.Fatalf("expected Config.Healthcheck to take precedence over top-level HealthCheck, got %+v", snap.Healthcheck)
	}
}

func TestCLIInspectorPlatformMismatch(t *testing.T) {
	cases := []struct {
		name   string
		os     string
		arch   string
		varian string
		target diff.PlatformSpec
	}{
		{
			name:   "arch mismatch",
			os:     "linux",
			arch:   "arm64",
			varian: "v8",
			target: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		},
		{
			name:   "os mismatch",
			os:     "windows",
			arch:   "amd64",
			target: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		},
		{
			name:   "variant mismatch",
			os:     "linux",
			arch:   "arm",
			varian: "v6",
			target: diff.PlatformSpec{OS: "linux", Arch: "arm", Variant: "v7"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sample := fmt.Sprintf(`[{
			  "Id": "sha256:abc",
			  "RepoDigests": ["nginx@sha256:def"],
			  "Os": %q,
			  "Architecture": %q,
			  "Variant": %q,
			  "Config": {}
			}]`, tc.os, tc.arch, tc.varian)

			insp := NewCLIInspector("docker", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				return []byte(sample), nil
			})
			snap, err := insp.InspectLocalImage(context.Background(), "nginx:latest", tc.target)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if snap.PlatformSupported {
				t.Fatalf("expected PlatformSupported=false for %s/%s/%s against %+v", tc.os, tc.arch, tc.varian, tc.target)
			}
		})
	}
}

func TestCLIInspectorErrorsAndEmptyArray(t *testing.T) {
	t.Run("empty json array", func(t *testing.T) {
		insp := NewCLIInspector("docker", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("[]"), nil
		})
		_, err := insp.InspectLocalImage(context.Background(), "missing:latest", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
		if err == nil {
			t.Fatal("expected error for empty JSON array, got nil")
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		insp := NewCLIInspector("docker", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return []byte("{not-json"), nil
		})
		_, err := insp.InspectLocalImage(context.Background(), "bad:latest", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
		if err == nil {
			t.Fatal("expected error for invalid JSON, got nil")
		}
	})

	t.Run("exec error propagation", func(t *testing.T) {
		boom := errors.New("No such image: foo:bar")
		insp := NewCLIInspector("docker", func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, boom
		})
		_, err := insp.InspectLocalImage(context.Background(), "foo:bar", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
		if err == nil || !errors.Is(err, boom) {
			t.Fatalf("expected wrapped boom error, got %v", err)
		}
	})
}

func TestNewCLIInspectorDefaultBin(t *testing.T) {
	var seenBin string
	insp := NewCLIInspector("", func(_ context.Context, bin string, _ ...string) ([]byte, error) {
		seenBin = bin
		return []byte(`[{"Id":"sha256:1","Os":"linux","Architecture":"amd64","Config":{}}]`), nil
	})
	if _, err := insp.InspectLocalImage(context.Background(), "alpine:3.20", diff.PlatformSpec{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenBin != "docker" {
		t.Fatalf("expected default bin 'docker', got %q", seenBin)
	}

	inspSpace := NewCLIInspector("   ", func(_ context.Context, bin string, _ ...string) ([]byte, error) {
		seenBin = bin
		return []byte(`[{"Id":"sha256:1","Os":"linux","Architecture":"amd64","Config":{}}]`), nil
	})
	if _, err := inspSpace.InspectLocalImage(context.Background(), "alpine:3.20", diff.PlatformSpec{OS: "linux", Arch: "amd64"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenBin != "docker" {
		t.Fatalf("expected whitespace bin to default to 'docker', got %q", seenBin)
	}
}

func TestCLIInspectorDefaultExecCapturesStdoutAndStderrSeparately(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	t.Run("stderr warnings do not corrupt stdout json", func(t *testing.T) {
		t.Setenv("DOCKFLIGHT_DAEMON_HELPER", "warn_and_json")
		insp := NewCLIInspector(exe, nil)
		snap, err := insp.InspectLocalImage(context.Background(), "nginx:latest", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if snap.Source != "daemon" || snap.IndexDigest != "sha256:deadbeef" {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
	})

	t.Run("stderr included in error on non-zero exit", func(t *testing.T) {
		t.Setenv("DOCKFLIGHT_DAEMON_HELPER", "fail_with_stderr")
		insp := NewCLIInspector(exe, nil)
		_, err := insp.InspectLocalImage(context.Background(), "nginx:latest", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
		if err == nil {
			t.Fatal("expected error when helper exits non-zero")
		}
		if !strings.Contains(err.Error(), "Error response from daemon: No such image") {
			t.Fatalf("expected stderr message in error, got: %v", err)
		}
	})
}

func init() {
	switch os.Getenv("DOCKFLIGHT_DAEMON_HELPER") {
	case "warn_and_json":
		fmt.Fprintln(os.Stderr, "WARNING: some daemon stderr warning")
		fmt.Fprint(os.Stdout, `[{"Id":"sha256:abc","RepoDigests":["nginx@sha256:deadbeef"],"Os":"linux","Architecture":"amd64","Config":{}}]`)
		os.Exit(0)
	case "fail_with_stderr":
		fmt.Fprintln(os.Stderr, "Error response from daemon: No such image: nginx:latest")
		os.Exit(1)
	}
}
