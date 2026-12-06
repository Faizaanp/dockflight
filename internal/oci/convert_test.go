package oci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

func TestNormalizePort(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"80", "80/tcp"},
		{" 8080 ", "8080/tcp"},
		{"5432/TCP", "5432/tcp"},
		{"53/UDP", "53/udp"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range tests {
		if got := NormalizePort(tc.in); got != tc.want {
			t.Errorf("NormalizePort(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSnapshotFromConfigFile(t *testing.T) {
	raw := `{
	  "architecture": "amd64",
	  "os": "linux",
	  "config": {
	    "User": "postgres",
	    "ExposedPorts": {"5432/tcp": {}, "8080": {}},
	    "Env": ["PATH=/usr/local/bin", "PGDATA=/var/lib/postgresql/18/docker"],
	    "Entrypoint": ["docker-entrypoint.sh"],
	    "Cmd": ["postgres"],
	    "Volumes": {"/var/lib/postgresql/": {}},
	    "WorkingDir": "/",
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
	}`
	cf, err := v1.ParseConfigFile(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	snap := SnapshotFromConfigFile("postgres:18", cf, diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if snap.Env["PGDATA"] != "/var/lib/postgresql/18/docker" {
		t.Fatalf("unexpected PGDATA: %q", snap.Env["PGDATA"])
	}
	if !snap.Volumes["/var/lib/postgresql"] {
		t.Fatalf("expected cleaned volume /var/lib/postgresql, got %v", snap.Volumes)
	}
	if !snap.ExposedPorts["5432/tcp"] || !snap.ExposedPorts["8080/tcp"] {
		t.Fatalf("expected 5432/tcp and 8080/tcp in ExposedPorts, got %v", snap.ExposedPorts)
	}
	if !snap.PlatformSupported {
		t.Fatalf("expected PlatformSupported = true")
	}
	if snap.Tag != "18" || !snap.HasExplicitTag || snap.IsDigestPinned {
		t.Fatalf("unexpected ref metadata: tag=%q explicit=%v pinned=%v", snap.Tag, snap.HasExplicitTag, snap.IsDigestPinned)
	}
	if snap.Repository != "library/postgres" {
		t.Fatalf("unexpected Repository: %q", snap.Repository)
	}
	if snap.Healthcheck == nil || snap.Healthcheck.Disabled || snap.Healthcheck.Retries != 3 {
		t.Fatalf("unexpected Healthcheck: %+v", snap.Healthcheck)
	}
	if snap.Labels["org.opencontainers.image.source"] != "https://github.com/docker-library/postgres" {
		t.Fatalf("unexpected Labels: %v", snap.Labels)
	}
}

func TestSnapshotRefTagAndDigestCombinations(t *testing.T) {
	cf := &v1.ConfigFile{OS: "linux", Architecture: "amd64"}
	target := diff.PlatformSpec{OS: "linux", Arch: "amd64"}
	digest := "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := []struct {
		name           string
		rawRef         string
		wantTag        string
		wantExplicit   bool
		wantPinned     bool
		wantRepository string
	}{
		{
			name:           "bare repo defaults to latest without explicit tag",
			rawRef:         "postgres",
			wantTag:        "latest",
			wantExplicit:   false,
			wantPinned:     false,
			wantRepository: "library/postgres",
		},
		{
			name:           "explicit latest tag",
			rawRef:         "postgres:latest",
			wantTag:        "latest",
			wantExplicit:   true,
			wantPinned:     false,
			wantRepository: "library/postgres",
		},
		{
			name:           "digest only",
			rawRef:         "postgres@" + digest,
			wantTag:        "",
			wantExplicit:   false,
			wantPinned:     true,
			wantRepository: "library/postgres",
		},
		{
			name:           "tag plus digest preserves Tag and HasExplicitTag",
			rawRef:         "postgres:18@" + digest,
			wantTag:        "18",
			wantExplicit:   true,
			wantPinned:     true,
			wantRepository: "library/postgres",
		},
		{
			name:           "registry with port and tag plus digest",
			rawRef:         "localhost:5000/myorg/app:v2.1@" + digest,
			wantTag:        "v2.1",
			wantExplicit:   true,
			wantPinned:     true,
			wantRepository: "myorg/app",
		},
		{
			name:           "registry with port and digest only (no tag)",
			rawRef:         "localhost:5000/myorg/app@" + digest,
			wantTag:        "",
			wantExplicit:   false,
			wantPinned:     true,
			wantRepository: "myorg/app",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap := SnapshotFromConfigFile(tc.rawRef, cf, target)
			if snap.Tag != tc.wantTag {
				t.Errorf("Tag = %q, want %q", snap.Tag, tc.wantTag)
			}
			if snap.HasExplicitTag != tc.wantExplicit {
				t.Errorf("HasExplicitTag = %v, want %v", snap.HasExplicitTag, tc.wantExplicit)
			}
			if snap.IsDigestPinned != tc.wantPinned {
				t.Errorf("IsDigestPinned = %v, want %v", snap.IsDigestPinned, tc.wantPinned)
			}
			if snap.Repository != tc.wantRepository {
				t.Errorf("Repository = %q, want %q", snap.Repository, tc.wantRepository)
			}
		})
	}
}

func TestSnapshotSinglePlatformVariantMatching(t *testing.T) {
	tests := []struct {
		name      string
		cfOS      string
		cfArch    string
		cfVariant string
		target    diff.PlatformSpec
		want      bool
	}{
		{"exact match with variant", "linux", "arm64", "v8", diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"}, true},
		{"empty config variant matches target variant", "linux", "arm64", "", diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"}, true},
		{"empty target variant matches config variant", "linux", "arm64", "v8", diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: ""}, true},
		{"mismatched variant fails", "linux", "arm", "v7", diff.PlatformSpec{OS: "linux", Arch: "arm", Variant: "v6"}, false},
		{"mismatched arch fails", "linux", "arm64", "v8", diff.PlatformSpec{OS: "linux", Arch: "amd64"}, false},
		{"mismatched os fails", "windows", "amd64", "", diff.PlatformSpec{OS: "linux", Arch: "amd64"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cf := &v1.ConfigFile{
				OS:           tc.cfOS,
				Architecture: tc.cfArch,
				Variant:      tc.cfVariant,
			}
			snap := SnapshotFromConfigFile("app:1", cf, tc.target)
			if snap.PlatformSupported != tc.want {
				t.Fatalf("PlatformSupported = %v, want %v", snap.PlatformSupported, tc.want)
			}
		})
	}
}

func TestSnapshotDisabledHealthcheck(t *testing.T) {
	cf := &v1.ConfigFile{
		OS:           "linux",
		Architecture: "amd64",
		Config: v1.Config{
			Healthcheck: &v1.HealthConfig{
				Test: []string{"NONE"},
			},
		},
	}
	snap := SnapshotFromConfigFile("app:1", cf, diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if snap.Healthcheck == nil || !snap.Healthcheck.Disabled {
		t.Fatalf("expected Healthcheck.Disabled = true, got %+v", snap.Healthcheck)
	}
}

func TestSnapshotFromCapturedPostgresFixtures(t *testing.T) {
	target := diff.PlatformSpec{OS: "linux", Arch: "amd64"}
	load := func(name, ref string) *diff.ImageSnapshot {
		t.Helper()
		f, err := os.Open(filepath.Join("..", "..", "testdata", "configs", name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		cf, err := v1.ParseConfigFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return SnapshotFromConfigFile(ref, cf, target)
	}

	pg17 := load("postgres17.json", "postgres:17")
	pg18 := load("postgres18.json", "postgres:18")

	if pg17.Env["PGDATA"] != "/var/lib/postgresql/data" {
		t.Fatalf("postgres17 PGDATA = %q, want /var/lib/postgresql/data", pg17.Env["PGDATA"])
	}
	if !pg17.Volumes["/var/lib/postgresql/data"] {
		t.Fatalf("postgres17 Volumes = %v, want /var/lib/postgresql/data", pg17.Volumes)
	}
	if pg18.Env["PGDATA"] != "/var/lib/postgresql/18/docker" {
		t.Fatalf("postgres18 PGDATA = %q, want /var/lib/postgresql/18/docker", pg18.Env["PGDATA"])
	}
	if !pg18.Volumes["/var/lib/postgresql"] {
		t.Fatalf("postgres18 Volumes = %v, want /var/lib/postgresql", pg18.Volumes)
	}
}
