package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faizaanp/dockflight/internal/diff"
)

func TestResolveGitHubRepo(t *testing.T) {
	cases := []struct {
		name     string
		snap     *diff.ImageSnapshot
		wantRepo string
		wantOK   bool
	}{
		{
			name:     "nil snapshot",
			snap:     nil,
			wantRepo: "",
			wantOK:   false,
		},
		{
			name: "oci source label plain",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/traefik/traefik"},
			},
			wantRepo: "traefik/traefik",
			wantOK:   true,
		},
		{
			name: "oci source label with .git and trailing slash",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/caddyserver/caddy.git/"},
			},
			wantRepo: "caddyserver/caddy",
			wantOK:   true,
		},
		{
			name: "oci source label with subpath",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/immich-app/immich/tree/main/server"},
			},
			wantRepo: "immich-app/immich",
			wantOK:   true,
		},
		{
			name: "non-github host falls back to curated map",
			snap: &diff.ImageSnapshot{
				Repository: "library/redis",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://gitlab.com/example/redis"},
			},
			wantRepo: "redis/redis",
			wantOK:   true,
		},
		{
			name: "malformed url falls back to curated map",
			snap: &diff.ImageSnapshot{
				Repository: "grafana/grafana",
				Labels:     map[string]string{"org.opencontainers.image.source": "://bad-url"},
			},
			wantRepo: "grafana/grafana",
			wantOK:   true,
		},
		{
			name: "non-github host without fallback returns false",
			snap: &diff.ImageSnapshot{
				Repository: "org/custom",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://gitlab.com/org/custom"},
			},
			wantRepo: "",
			wantOK:   false,
		},
		{
			name: "curated fallback case-insensitive",
			snap: &diff.ImageSnapshot{
				Repository: " Library/Traefik ",
			},
			wantRepo: "traefik/traefik",
			wantOK:   true,
		},
		{
			name: "missing label and unknown repo",
			snap: &diff.ImageSnapshot{
				Repository: "myorg/private-service",
			},
			wantRepo: "",
			wantOK:   false,
		},
		{
			name: "valid dotted repo name accepted",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/vercel/next.js"},
			},
			wantRepo: "vercel/next.js",
			wantOK:   true,
		},
		{
			name: "dotdot after trimming .git suffix rejected",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/owner/...git"},
			},
			wantRepo: "",
			wantOK:   false,
		},
		{
			name: "backslash or invalid segment character rejected",
			snap: &diff.ImageSnapshot{
				Repository: "org/app",
				Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/owner/repo%5c.."},
			},
			wantRepo: "",
			wantOK:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRepo, gotOK := ResolveGitHubRepo(tc.snap)
			if gotRepo != tc.wantRepo || gotOK != tc.wantOK {
				t.Fatalf("ResolveGitHubRepo() = (%q, %v), want (%q, %v)", gotRepo, gotOK, tc.wantRepo, tc.wantOK)
			}
		})
	}
}

func TestScanBreakingAndMentionedProducesMedium(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/traefik/traefik/releases" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header when token is unset, got %q", r.Header.Get("Authorization"))
		}
		_ = json.NewEncoder(w).Encode([]ghRelease{
			{
				TagName: "v3.0.0",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				Body:    "Breaking change: TRAEFIK_API_DASHBOARD and /etc/traefik configuration syntax changed.",
			},
		})
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	oldSnap := &diff.ImageSnapshot{Ref: "traefik:v2.11", Repository: "library/traefik", Tag: "v2.11"}
	newSnap := &diff.ImageSnapshot{
		Ref:        "traefik:v3.0.0",
		Repository: "library/traefik",
		Tag:        "v3.0.0",
		Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/traefik/traefik"},
	}
	spec := &diff.ServiceSpec{
		Name:             "proxy",
		ContainerEnvKeys: map[string]bool{"TRAEFIK_API_DASHBOARD": true, "Z_OTHER": true},
		Mounts:           []diff.MountSpec{{Target: "/etc/traefik", Type: "bind"}},
	}

	findings := sc.Scan(context.Background(), oldSnap, newSnap, spec)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %d: %+v", len(findings), findings)
	}
	f := findings[0]
	if f.RuleID != "RELEASE_NOTES_ADVISORY" {
		t.Fatalf("unexpected RuleID: %q", f.RuleID)
	}
	if f.Severity != diff.SeverityMedium {
		t.Fatalf("expected SeverityMedium (never HIGH/CRITICAL), got %s", f.Severity)
	}
	if f.Service != "proxy" || f.OldRef != "traefik:v2.11" || f.NewRef != "traefik:v3.0.0" {
		t.Fatalf("unexpected refs/service: %+v", f)
	}
	if f.DocsURL != diff.DocsURLFor("RELEASE_NOTES_ADVISORY") {
		t.Fatalf("unexpected DocsURL: %q", f.DocsURL)
	}
	joinedEv := strings.Join(f.Evidence, "\n")
	if !strings.Contains(joinedEv, "env `TRAEFIK_API_DASHBOARD`") || !strings.Contains(joinedEv, "mount `/etc/traefik`") {
		t.Fatalf("expected env and mount mentions in evidence, got %v", f.Evidence)
	}
	if !strings.Contains(f.Fix, "https://github.com/traefik/traefik/releases/tag/v3.0.0") {
		t.Fatalf("expected HTMLURL in Fix, got %q", f.Fix)
	}
}

func TestScanBreakingOnlyProducesInfo(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]ghRelease{
			{
				TagName: "v3.0.0",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				Body:    "BREAKING: removed support for legacy v1 routers.",
			},
		})
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	oldSnap := &diff.ImageSnapshot{Ref: "traefik:v2.11", Repository: "library/traefik", Tag: "v2.11"}
	newSnap := &diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"}
	spec := &diff.ServiceSpec{Name: "proxy"}

	findings := sc.Scan(context.Background(), oldSnap, newSnap, spec)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %+v", findings)
	}
	if findings[0].Severity != diff.SeverityInfo {
		t.Fatalf("expected SeverityInfo for breaking keyword only, got %s", findings[0].Severity)
	}
}

func TestScanMentionOnlyProducesInfo(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]ghRelease{
			{
				TagName: "v3.0.0",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				Body:    "Improved reload speed when reading files under /etc/traefik and REDIS_PORT.",
			},
		})
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	oldSnap := &diff.ImageSnapshot{Ref: "traefik:v2.11", Repository: "library/traefik", Tag: "v2.11"}
	newSnap := &diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"}
	spec := &diff.ServiceSpec{
		Name:             "proxy",
		ContainerEnvKeys: map[string]bool{"REDIS_PORT": true},
		Mounts:           []diff.MountSpec{{Target: "/etc/traefik", Type: "bind"}},
	}

	findings := sc.Scan(context.Background(), oldSnap, newSnap, spec)
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %+v", findings)
	}
	if findings[0].Severity != diff.SeverityInfo {
		t.Fatalf("expected SeverityInfo for mention only, got %s", findings[0].Severity)
	}
	if findings[0].Summary != "Upstream release notes mention configured service settings" {
		t.Fatalf("unexpected Summary: %q", findings[0].Summary)
	}
}

func TestScanBenignReleaseNotesReturnsNil(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]ghRelease{
			{
				TagName: "v3.0.1",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.1",
				Body:    "Routine dependency bumps and typo fixes.",
			},
		})
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	oldSnap := &diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"}
	newSnap := &diff.ImageSnapshot{Ref: "traefik:v3.0.1", Repository: "library/traefik", Tag: "v3.0.1"}
	spec := &diff.ServiceSpec{
		Name:             "proxy",
		ContainerEnvKeys: map[string]bool{"MY_APP_ENV": true},
		Mounts:           []diff.MountSpec{{Target: "/var/lib/app", Type: "volume"}},
	}

	if findings := sc.Scan(context.Background(), oldSnap, newSnap, spec); findings != nil {
		t.Fatalf("expected nil for benign release notes, got %+v", findings)
	}
}

func TestScanZeroHTTPCallsForUnknownRepoSameTagOrEmptyTag(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})

	// Unknown repo
	if f := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/unknown:1", Repository: "org/unknown", Tag: "1"},
		&diff.ImageSnapshot{Ref: "org/unknown:2", Repository: "org/unknown", Tag: "2"},
		&diff.ServiceSpec{Name: "app"},
	); f != nil {
		t.Fatalf("expected nil for unknown repo, got %+v", f)
	}

	// Same tag
	if f := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"},
		&diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"},
		&diff.ServiceSpec{Name: "proxy"},
	); f != nil {
		t.Fatalf("expected nil for same tag, got %+v", f)
	}

	// Empty new tag (digest-only ref)
	if f := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"},
		&diff.ImageSnapshot{Ref: "traefik@sha256:abc", Repository: "library/traefik", Tag: ""},
		&diff.ServiceSpec{Name: "proxy"},
	); f != nil {
		t.Fatalf("expected nil for empty new tag, got %+v", f)
	}

	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests, got %d", hits.Load())
	}
}

func TestScanGracefulDegradationOnErrorsAndTimeout(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
		got := sc.Scan(context.Background(),
			&diff.ImageSnapshot{Ref: "traefik:v2", Repository: "library/traefik", Tag: "v2"},
			&diff.ImageSnapshot{Ref: "traefik:v3", Repository: "library/traefik", Tag: "v3"},
			&diff.ServiceSpec{Name: "proxy"},
		)
		srv.Close()
		if got != nil {
			t.Fatalf("HTTP %d: expected nil, got %+v", status, got)
		}
	}

	// Malformed JSON
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not valid json"))
	}))
	scBad := NewScanner(ScannerOptions{APIBaseURL: badJSONSrv.URL})
	if got := scBad.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v2", Repository: "library/traefik", Tag: "v2"},
		&diff.ImageSnapshot{Ref: "traefik:v3", Repository: "library/traefik", Tag: "v3"},
		&diff.ServiceSpec{Name: "proxy"},
	); got != nil {
		t.Fatalf("malformed JSON: expected nil, got %+v", got)
	}
	badJSONSrv.Close()

	// Closed / unreachable server
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()
	scClosed := NewScanner(ScannerOptions{APIBaseURL: closedURL})
	if got := scClosed.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v2", Repository: "library/traefik", Tag: "v2"},
		&diff.ImageSnapshot{Ref: "traefik:v3", Repository: "library/traefik", Tag: "v3"},
		&diff.ServiceSpec{Name: "proxy"},
	); got != nil {
		t.Fatalf("closed server: expected nil, got %+v", got)
	}

	// Context timeout
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	scSlow := NewScanner(ScannerOptions{APIBaseURL: slowSrv.URL, Timeout: 25 * time.Millisecond})
	if got := scSlow.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v2", Repository: "library/traefik", Tag: "v2"},
		&diff.ImageSnapshot{Ref: "traefik:v3", Repository: "library/traefik", Tag: "v3"},
		&diff.ServiceSpec{Name: "proxy"},
	); got != nil {
		t.Fatalf("timeout: expected nil, got %+v", got)
	}
}

func TestScanGitHubTokenHeaderAndNoSecretLeak(t *testing.T) {
	const sentinelToken = "ghp_SUPER_SECRET_SENTINEL_TOKEN_999"
	t.Setenv("GITHUB_TOKEN", sentinelToken)

	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode([]ghRelease{
			{
				TagName: "v3.0.0",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				Body:    "Breaking change: TRAEFIK_LOG_LEVEL changed.",
			},
		})
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	findings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v2.11", Repository: "library/traefik", Tag: "v2.11"},
		&diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"},
		&diff.ServiceSpec{Name: "proxy", ContainerEnvKeys: map[string]bool{"TRAEFIK_LOG_LEVEL": true}},
	)
	if seenAuth != "Bearer "+sentinelToken {
		t.Fatalf("expected Bearer token header, got %q", seenAuth)
	}
	if len(findings) != 1 {
		t.Fatalf("expected 1 finding, got %+v", findings)
	}
	raw, _ := json.Marshal(findings)
	if strings.Contains(string(raw), sentinelToken) {
		t.Fatalf("GITHUB_TOKEN leaked into finding output: %s", string(raw))
	}
}

func TestScanReleaseMatchingAndBoundaries(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	releases := []ghRelease{
		{
			TagName: "v3.3.1",
			Draft:   true,
			HTMLURL: "https://github.com/org/repo/releases/tag/v3.3.1",
			Body:    "Breaking change in draft",
		},
		{
			TagName:    "v3.3.0-rc1",
			Prerelease: true,
			HTMLURL:    "https://github.com/org/repo/releases/tag/v3.3.0-rc1",
			Body:       "Breaking change in prerelease",
		},
		{
			TagName: "v3.2.0",
			HTMLURL: "https://github.com/org/repo/releases/tag/v3.2.0",
			Body:    "Breaking change in v3.2.0: SUPPORTED and IMPORT flags updated, /database and /data-old migrated, and /etc/traefik-old appears before /etc/traefik/traefik.yml.",
		},
		{
			TagName: "18.0",
			HTMLURL: "https://github.com/org/repo/releases/tag/18.0",
			Body:    "Breaking change in 18.0",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(releases)
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	repoLabels := map[string]string{"org.opencontainers.image.source": "https://github.com/org/repo"}

	// 1. Draft and Prerelease skipped when target is "latest" -> falls back to v3.2.0 (newest eligible)
	latestFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v3.1.0", Repository: "org/repo", Tag: "v3.1.0", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:latest", Repository: "org/repo", Tag: "latest", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(latestFindings) != 1 || !strings.Contains(latestFindings[0].Fix, "v3.2.0") {
		t.Fatalf("latest should skip draft/prerelease and select v3.2.0, got %+v", latestFindings)
	}

	// 2. Prerelease matched when newSnap.Tag is itself a prerelease
	preFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v3.2.0", Repository: "org/repo", Tag: "v3.2.0", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:3.3.0-rc1-alpine", Repository: "org/repo", Tag: "3.3.0-rc1-alpine", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(preFindings) != 1 || !strings.Contains(preFindings[0].Fix, "v3.3.0-rc1") {
		t.Fatalf("prerelease tag should match v3.3.0-rc1, got %+v", preFindings)
	}

	// 3. Flavor-suffixed tag v3.2.0-alpine matches v3.2.0 + boundary checks
	flavorFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v3.1.0", Repository: "org/repo", Tag: "v3.1.0", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:v3.2.0-alpine3.20", Repository: "org/repo", Tag: "v3.2.0-alpine3.20", Labels: repoLabels},
		&diff.ServiceSpec{
			Name:             "app",
			ContainerEnvKeys: map[string]bool{"PORT": true},
			Mounts: []diff.MountSpec{
				{Target: "/data", Type: "volume"},
				{Target: "/etc/traefik", Type: "bind"},
			},
		},
	)
	if len(flavorFindings) != 1 {
		t.Fatalf("expected 1 finding, got %+v", flavorFindings)
	}
	ev := strings.Join(flavorFindings[0].Evidence, "\n")
	if strings.Contains(ev, "`PORT`") {
		t.Fatalf("PORT must not match SUPPORTED/IMPORT: %s", ev)
	}
	if strings.Contains(ev, "`/data`") {
		t.Fatalf("/data must not match /database or /data-old: %s", ev)
	}
	if !strings.Contains(ev, "mount `/etc/traefik`") {
		t.Fatalf("/etc/traefik should match /etc/traefik/traefik.yml even after /etc/traefik-old: %s", ev)
	}
	if flavorFindings[0].Severity != diff.SeverityMedium {
		t.Fatalf("expected SeverityMedium with /etc/traefik match + breaking keyword, got %s", flavorFindings[0].Severity)
	}

	// 4. Flavor-suffixed 18.0-bookworm matches 18.0
	bookwormFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:17", Repository: "org/repo", Tag: "17", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:18.0-bookworm", Repository: "org/repo", Tag: "18.0-bookworm", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(bookwormFindings) != 1 || !strings.Contains(bookwormFindings[0].Fix, "18.0") {
		t.Fatalf("18.0-bookworm should match 18.0, got %+v", bookwormFindings)
	}

	// 5. Major-only tag v3 matches newest eligible 3.x.y (v3.2.0, skipping draft/prerelease)
	majorFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v2", Repository: "org/repo", Tag: "v2", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:v3", Repository: "org/repo", Tag: "v3", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(majorFindings) != 1 || !strings.Contains(majorFindings[0].Fix, "v3.2.0") {
		t.Fatalf("v3 major-only tag should match v3.2.0, got %+v", majorFindings)
	}

	// 5b. Minor-only tag v3.2 matches v3.2.0
	minorFindings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v3.1", Repository: "org/repo", Tag: "v3.1", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:v3.2", Repository: "org/repo", Tag: "v3.2", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(minorFindings) != 1 || !strings.Contains(minorFindings[0].Fix, "v3.2.0") {
		t.Fatalf("v3.2 minor-only tag should match v3.2.0, got %+v", minorFindings)
	}

	// 6. Unmatched non-latest tag returns nil (never emit v3.x notes for v2.11.11)
	if unmatched := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/repo:v2.11.10", Repository: "org/repo", Tag: "v2.11.10", Labels: repoLabels},
		&diff.ImageSnapshot{Ref: "org/repo:v2.11.11", Repository: "org/repo", Tag: "v2.11.11", Labels: repoLabels},
		&diff.ServiceSpec{Name: "app"},
	); unmatched != nil {
		t.Fatalf("unmatched tag v2.11.11 must return nil, got %+v", unmatched)
	}
}

func TestScanTagFallbackAndCommandFlagMatching(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/traefik/traefik/releases":
			// Simulate v3.0.0 aged out of the 100 most recent releases
			_ = json.NewEncoder(w).Encode([]ghRelease{
				{TagName: "v3.9.0", HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.9.0", Body: "patch release"},
			})
		case "/repos/traefik/traefik/releases/tags/v3.0.0":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v3.0.0",
				HTMLURL: "https://github.com/traefik/traefik/releases/tag/v3.0.0",
				Body:    "Please follow the migration guide: providers.docker.swarmMode was replaced by the swarm provider.",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL, Timeout: 2 * time.Second})
	findings := sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "traefik:v2.11", Repository: "library/traefik", Tag: "v2.11"},
		&diff.ImageSnapshot{Ref: "traefik:v3.0.0", Repository: "library/traefik", Tag: "v3.0.0"},
		&diff.ServiceSpec{
			Name:        "proxy",
			CommandArgs: []string{"--providers.docker.swarmMode=true"},
		},
	)
	if len(findings) != 1 {
		t.Fatalf("expected 1 advisory finding via tag fallback, got %+v", findings)
	}
	if findings[0].Severity != diff.SeverityMedium {
		t.Fatalf("expected MEDIUM severity when migration guide + command flag match, got %s (%+v)", findings[0].Severity, findings[0])
	}
	joined := strings.Join(findings[0].Evidence, "\n")
	if !strings.Contains(joined, "swarmMode") {
		t.Fatalf("expected swarmMode command flag in evidence, got %q", joined)
	}
}
