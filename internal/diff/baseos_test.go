package diff

import (
	"strings"
	"testing"
)

func TestClassifyBaseOS(t *testing.T) {
	tests := []struct {
		name string
		snap *ImageSnapshot
		want string
	}{
		{
			name: "nil snapshot",
			snap: nil,
			want: "",
		},
		{
			name: "distroless precedence over static-debian12",
			snap: func() *ImageSnapshot {
				s := baseSnap("gcr.io/distroless/static-debian12:nonroot", "distroless/static-debian12", "nonroot")
				s.Registry = "gcr.io"
				return s
			}(),
			want: "distroless",
		},
		{
			name: "distroless from base label overrides debian tag",
			snap: func() *ImageSnapshot {
				s := baseSnap("org/app:1.0-bookworm", "org/app", "1.0-bookworm")
				s.Labels = map[string]string{"org.opencontainers.image.base.name": "gcr.io/distroless/base-debian12"}
				return s
			}(),
			want: "distroless",
		},
		{
			name: "distroless from tag",
			snap: baseSnap("org/app:1.0-distroless", "org/app", "1.0-distroless"),
			want: "distroless",
		},
		{
			name: "alpine from normalized library/alpine repo",
			snap: baseSnap("alpine:3.20", "library/alpine", "3.20"),
			want: "alpine/musl",
		},
		{
			name: "alpine from bare alpine repo",
			snap: baseSnap("alpine:3.20", "alpine", "3.20"),
			want: "alpine/musl",
		},
		{
			name: "alpine from -alpine tag",
			snap: baseSnap("nginx:1.27-alpine", "library/nginx", "1.27-alpine"),
			want: "alpine/musl",
		},
		{
			name: "alpine precedence over -slim in alpine-slim tag",
			snap: baseSnap("nginx:1.27-alpine-slim", "library/nginx", "1.27-alpine-slim"),
			want: "alpine/musl",
		},
		{
			name: "alpine from base label",
			snap: func() *ImageSnapshot {
				s := baseSnap("org/app:1.0", "org/app", "1.0")
				s.Labels = map[string]string{"org.opencontainers.image.base.name": "docker.io/library/alpine:3.20"}
				return s
			}(),
			want: "alpine/musl",
		},
		{
			name: "debian from library/debian repo",
			snap: baseSnap("debian:12", "library/debian", "12"),
			want: "debian/glibc",
		},
		{
			name: "debian from bare debian repo",
			snap: baseSnap("debian:12", "debian", "12"),
			want: "debian/glibc",
		},
		{
			name: "ubuntu from library/ubuntu repo",
			snap: baseSnap("ubuntu:24.04", "library/ubuntu", "24.04"),
			want: "debian/glibc",
		},
		{
			name: "ubuntu from bare ubuntu repo",
			snap: baseSnap("ubuntu:24.04", "ubuntu", "24.04"),
			want: "debian/glibc",
		},
		{
			name: "debian from tag suffix -bookworm and exact slim",
			snap: baseSnap("python:3.12-bookworm", "library/python", "3.12-bookworm"),
			want: "debian/glibc",
		},
		{
			name: "debian from exact slim tag",
			snap: baseSnap("python:slim", "library/python", "slim"),
			want: "debian/glibc",
		},
		{
			name: "debian from base label codename",
			snap: func() *ImageSnapshot {
				s := baseSnap("org/app:2.0", "org/app", "2.0")
				s.Labels = map[string]string{"org.opencontainers.image.base.name": "debian:trixie-slim"}
				return s
			}(),
			want: "debian/glibc",
		},
		{
			name: "unknown OS when no signal present",
			snap: baseSnap("org/app:1.0", "org/app", "1.0"),
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyBaseOS(tc.snap); got != tc.want {
				t.Fatalf("classifyBaseOS() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEvalBaseOSShift(t *testing.T) {
	t.Run("debian:12 to alpine:3.20 without command or shell healthcheck emits INFO", func(t *testing.T) {
		oldSnap := baseSnap("debian:12", "library/debian", "12")
		newSnap := baseSnap("alpine:3.20", "library/alpine", "3.20")
		spec := &ServiceSpec{Name: "web"}

		findings := Evaluate(oldSnap, newSnap, spec)
		if !hasRule(findings, "BASE_OS_SHIFT", SeverityInfo) {
			t.Fatalf("expected INFO BASE_OS_SHIFT, got %+v", findings)
		}
		for _, f := range findings {
			if f.RuleID == "BASE_OS_SHIFT" {
				if f.Service != "web" {
					t.Fatalf("expected Service=web, got %q", f.Service)
				}
				if f.DocsURL != DocsURLFor("BASE_OS_SHIFT") {
					t.Fatalf("unexpected DocsURL %q", f.DocsURL)
				}
				if len(f.Evidence) == 0 || !strings.Contains(f.Evidence[0], "debian/glibc -> alpine/musl") {
					t.Fatalf("expected evidence with debian/glibc -> alpine/musl, got %+v", f.Evidence)
				}
				if !strings.Contains(f.Impact, "musl") {
					t.Fatalf("expected musl impact detail, got %q", f.Impact)
				}
			}
		}
	})

	t.Run("HasExplicitCommand escalates Compose BASE_OS_SHIFT to MEDIUM without leaking args", func(t *testing.T) {
		oldSnap := baseSnap("python:3.12-bookworm", "library/python", "3.12-bookworm")
		newSnap := baseSnap("python:3.12-alpine", "library/python", "3.12-alpine")
		spec := &ServiceSpec{
			Name:               "worker",
			HasExplicitCommand: true,
			CommandArgs:        []string{"sh", "-c", "TOKEN=SUPER_SECRET ./run.sh"},
		}

		findings := Evaluate(oldSnap, newSnap, spec)
		if !hasRule(findings, "BASE_OS_SHIFT", SeverityMedium) {
			t.Fatalf("expected MEDIUM BASE_OS_SHIFT when HasExplicitCommand is true, got %+v", findings)
		}
		for _, f := range findings {
			if f.RuleID == "BASE_OS_SHIFT" && strings.Contains(f.ComposeCollide, "SUPER_SECRET") {
				t.Fatalf("ComposeCollide leaked raw CommandArgs: %q", f.ComposeCollide)
			}
		}
	})

	t.Run("CMD-SHELL healthcheck escalates BASE_OS_SHIFT to MEDIUM in Compose and standalone", func(t *testing.T) {
		oldSnap := baseSnap("org/app:1.0-debian", "org/app", "1.0-debian")
		newSnap := baseSnap("gcr.io/distroless/static-debian12:nonroot", "distroless/static-debian12", "nonroot")
		newSnap.Registry = "gcr.io"
		newSnap.Healthcheck = &HealthcheckSpec{Test: []string{"CMD-SHELL", "wget -qO- http://localhost:8080/health || exit 1"}}

		composeFindings := Evaluate(oldSnap, newSnap, &ServiceSpec{Name: "api"})
		if !hasRule(composeFindings, "BASE_OS_SHIFT", SeverityMedium) {
			t.Fatalf("expected MEDIUM BASE_OS_SHIFT for CMD-SHELL healthcheck in compose mode, got %+v", composeFindings)
		}
		for _, f := range composeFindings {
			if f.RuleID == "BASE_OS_SHIFT" && !strings.Contains(f.Impact, "/bin/sh") {
				t.Fatalf("expected distroless impact to mention /bin/sh, got %q", f.Impact)
			}
		}

		standaloneFindings := Evaluate(oldSnap, newSnap, nil)
		if !hasRule(standaloneFindings, "BASE_OS_SHIFT", SeverityMedium) {
			t.Fatalf("expected MEDIUM BASE_OS_SHIFT for CMD-SHELL healthcheck in standalone mode, got %+v", standaloneFindings)
		}
		for _, f := range standaloneFindings {
			if f.RuleID == "BASE_OS_SHIFT" && f.Service != "" {
				t.Fatalf("expected empty Service in standalone diff mode, got %q", f.Service)
			}
		}
	})

	t.Run("non-shell CMD healthcheck stays INFO in standalone and Compose without explicit command", func(t *testing.T) {
		oldSnap := baseSnap("org/app:1.0-bookworm", "org/app", "1.0-bookworm")
		newSnap := baseSnap("org/app:1.0-alpine", "org/app", "1.0-alpine")
		newSnap.Healthcheck = &HealthcheckSpec{Test: []string{"CMD", "/bin/healthcheck"}}

		for _, spec := range []*ServiceSpec{nil, {Name: "api"}} {
			findings := Evaluate(oldSnap, newSnap, spec)
			if !hasRule(findings, "BASE_OS_SHIFT", SeverityInfo) {
				t.Fatalf("expected INFO BASE_OS_SHIFT for non-shell CMD healthcheck (spec=%v), got %+v", spec, findings)
			}
			if hasRule(findings, "BASE_OS_SHIFT", SeverityMedium) {
				t.Fatalf("non-shell CMD healthcheck must not escalate BASE_OS_SHIFT to MEDIUM: %+v", findings)
			}
		}
	})

	t.Run("disabled CMD-SHELL healthcheck stays INFO", func(t *testing.T) {
		oldSnap := baseSnap("org/app:1.0-bookworm", "org/app", "1.0-bookworm")
		newSnap := baseSnap("org/app:1.0-alpine", "org/app", "1.0-alpine")
		newSnap.Healthcheck = &HealthcheckSpec{
			Disabled: true,
			Test:     []string{"CMD-SHELL", "exit 1"},
		}
		findings := Evaluate(oldSnap, newSnap, &ServiceSpec{Name: "api"})
		if !hasRule(findings, "BASE_OS_SHIFT", SeverityInfo) || hasRule(findings, "BASE_OS_SHIFT", SeverityMedium) {
			t.Fatalf("disabled healthcheck must stay INFO, got %+v", findings)
		}
	})

	t.Run("same OS and unknown OS are no-ops", func(t *testing.T) {
		sameOld := baseSnap("nginx:1.26-alpine", "library/nginx", "1.26-alpine")
		sameNew := baseSnap("nginx:1.27-alpine", "library/nginx", "1.27-alpine")
		for _, f := range Evaluate(sameOld, sameNew, &ServiceSpec{Name: "web", HasExplicitCommand: true}) {
			if f.RuleID == "BASE_OS_SHIFT" {
				t.Fatalf("same OS family must not emit BASE_OS_SHIFT: %+v", f)
			}
		}

		unkOld := baseSnap("org/app:1.0", "org/app", "1.0")
		unkNew := baseSnap("org/app:2.0-alpine", "org/app", "2.0-alpine")
		for _, f := range Evaluate(unkOld, unkNew, &ServiceSpec{Name: "web", HasExplicitCommand: true}) {
			if f.RuleID == "BASE_OS_SHIFT" {
				t.Fatalf("unknown old OS must not emit BASE_OS_SHIFT: %+v", f)
			}
		}
	})
}
