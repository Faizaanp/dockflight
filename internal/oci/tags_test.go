package oci

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

func TestSelectNewestSemverTag_FlavorAndPrefixPreservation(t *testing.T) {
	tests := []struct {
		name    string
		current string
		tags    []string
		want    string
		wantOK  bool
	}{
		{
			name:    "preserves alpine flavor and skips bare or bookworm or rc1 or calver",
			current: "17.1-alpine",
			tags:    []string{"17.1-alpine", "17.4-alpine", "18.0", "18.0-bookworm", "18.1-alpine", "19.0-rc1-alpine", "2026.01", "latest"},
			want:    "18.1-alpine",
			wantOK:  true,
		},
		{
			name:    "preserves v prefix",
			current: "v2.11.2",
			tags:    []string{"v2.11.2", "v3.3.0", "3.4.0", "v3.4.0-beta1", "V3.5.0"},
			want:    "v3.3.0",
			wantOK:  true,
		},
		{
			name:    "rejects mismatched v prefix when current has no v",
			current: "2.11.2",
			tags:    []string{"2.11.2", "v3.3.0"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "bare numeric matches only bare numeric",
			current: "17",
			tags:    []string{"17", "17.4", "18.0-alpine", "18.0-bookworm", "18.2"},
			want:    "18.2",
			wantOK:  true,
		},
		{
			name:    "multi-part flavor preserved exactly",
			current: "17.1-alpine3.20",
			tags:    []string{"17.1-alpine3.20", "18.0-alpine3.19", "18.0-alpine", "18.1-alpine3.20"},
			want:    "18.1-alpine3.20",
			wantOK:  true,
		},
		{
			name:    "already on newest tag returns false",
			current: "18.1-alpine",
			tags:    []string{"17.4-alpine", "18.0-alpine", "18.1-alpine", "19.0-bookworm"},
			want:    "",
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectNewestSemverTag(tc.current, tc.tags)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("SelectNewestSemverTag(%q, %v) = (%q, %v), want (%q, %v)", tc.current, tc.tags, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestSelectNewestSemverTag_PreReleaseAndFalseRejection(t *testing.T) {
	tests := []struct {
		name    string
		current string
		tags    []string
		want    string
		wantOK  bool
	}{
		{
			name:    "skips all pre-release tokens exact and numeric-suffixed",
			current: "1.0.0-alpine",
			tags: []string{
				"1.0.0-alpine",
				"2.0.0-rc-alpine",
				"2.0.0-rc1-alpine",
				"2.0.0-alpha-alpine",
				"2.0.0-alpha01-alpine",
				"2.0.0-beta-alpine",
				"2.0.0-beta2-alpine",
				"2.0.0-dev-alpine",
				"2.0.0-dev3-alpine",
				"2.0.0-nightly-alpine",
				"2.0.0-preview-alpine",
				"2.0.0-preview1-alpine",
				"2.0.0-alpine-rc.1",
				"2.0.0-alpine_beta_2",
			},
			want:   "",
			wantOK: false,
		},
		{
			name:    "does not false-reject devuan",
			current: "1.0.0-devuan",
			tags:    []string{"1.0.0-devuan", "1.1.0-devuan", "2.0.0-dev1"},
			want:    "1.1.0-devuan",
			wantOK:  true,
		},
		{
			name:    "does not false-reject developer",
			current: "1.0.0-developer",
			tags:    []string{"1.0.0-developer", "1.2.0-developer", "2.0.0-dev"},
			want:    "1.2.0-developer",
			wantOK:  true,
		},
		{
			name:    "rejects pre-release current tag",
			current: "1.0.0-rc1",
			tags:    []string{"1.0.0-rc1", "1.0.0-rc2", "2.0.0"},
			want:    "",
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectNewestSemverTag(tc.current, tc.tags)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("SelectNewestSemverTag(%q, %v) = (%q, %v), want (%q, %v)", tc.current, tc.tags, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestSelectNewestSemverTag_CalVerLatestAndStrictNewerGuard(t *testing.T) {
	tests := []struct {
		name    string
		current string
		tags    []string
		want    string
		wantOK  bool
	}{
		{
			name:    "rejects latest current tag",
			current: "latest",
			tags:    []string{"latest", "1.0.0", "2.0.0"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "rejects empty current tag",
			current: "",
			tags:    []string{"1.0.0", "2.0.0"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "rejects CalVer year current and candidate tags",
			current: "2026.01",
			tags:    []string{"2026.01", "2026.02", "2027.01"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "rejects compact CalVer YYYYMMDD",
			current: "20260101",
			tags:    []string{"20260101", "20260201"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "rejects zero-padded 2-digit year CalVer 24.04 and 26.04",
			current: "24.04",
			tags:    []string{"24.04", "24.10", "26.04"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "skips CalVer candidates when current is semver",
			current: "17.1",
			tags:    []string{"17.1", "24.04", "26.04", "2026.01", "20260101", "18.0"},
			want:    "18.0",
			wantOK:  true,
		},
		{
			name:    "strict newer guard: 18 is NOT beaten by 18.0 or 18.0.0",
			current: "18",
			tags:    []string{"18", "18.0", "18.0.0"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "strict newer guard: 18.0 is NOT beaten by 18.0.0",
			current: "18.0",
			tags:    []string{"18", "18.0", "18.0.0"},
			want:    "",
			wantOK:  false,
		},
		{
			name:    "strict newer guard: 18 is beaten by 18.0.1",
			current: "18",
			tags:    []string{"18", "18.0", "18.0.1"},
			want:    "18.0.1",
			wantOK:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := SelectNewestSemverTag(tc.current, tc.tags)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("SelectNewestSemverTag(%q, %v) = (%q, %v), want (%q, %v)", tc.current, tc.tags, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestSelectNewestSemverTag_DeterministicTieBreakingOrderIndependent(t *testing.T) {
	// Strictly newer candidates 18.0-alpine vs 18.0.0-alpine both beat 17.0-alpine
	// and tie on (18, 0, 0). Higher segCount (3 > 2) must win in any order.
	cur := "17.0-alpine"
	order1 := []string{"18.0-alpine", "18.0.0-alpine"}
	order2 := []string{"18.0.0-alpine", "18.0-alpine"}

	got1, ok1 := SelectNewestSemverTag(cur, order1)
	got2, ok2 := SelectNewestSemverTag(cur, order2)
	if !ok1 || !ok2 || got1 != "18.0.0-alpine" || got2 != "18.0.0-alpine" {
		t.Fatalf("expected deterministic 18.0.0-alpine in both orders, got (%q, %v) and (%q, %v)", got1, ok1, got2, ok2)
	}

	// Same segCount and same (major, minor, patch): lexicographically greater raw wins regardless of order.
	lex1 := []string{"18.01-alpine", "18.1-alpine"}
	lex2 := []string{"18.1-alpine", "18.01-alpine"}
	lg1, lok1 := SelectNewestSemverTag(cur, lex1)
	lg2, lok2 := SelectNewestSemverTag(cur, lex2)
	if !lok1 || !lok2 || lg1 != "18.1-alpine" || lg2 != "18.1-alpine" {
		t.Fatalf("expected lexicographic tie-breaker 18.1-alpine in both orders, got (%q, %v) and (%q, %v)", lg1, lok1, lg2, lok2)
	}
}

func TestReplaceTag(t *testing.T) {
	tests := []struct {
		name    string
		rawRef  string
		newTag  string
		want    string
		wantErr bool
	}{
		{
			name:   "simple repo and tag",
			rawRef: "postgres:17.1-alpine",
			newTag: "18.1-alpine",
			want:   "postgres:18.1-alpine",
		},
		{
			name:   "strips digest and preserves host:port",
			rawRef: "127.0.0.1:5000/org/app:1.0@sha256:abc",
			newTag: "2.0",
			want:   "127.0.0.1:5000/org/app:2.0",
		},
		{
			name:   "preserves localhost:port on untagged ref",
			rawRef: "localhost:5000/org/app",
			newTag: "2.0",
			want:   "localhost:5000/org/app:2.0",
		},
		{
			name:   "untagged official image",
			rawRef: "postgres",
			newTag: "18.1-alpine",
			want:   "postgres:18.1-alpine",
		},
		{
			name:   "digest-only ref strips digest and appends new tag",
			rawRef: "ghcr.io/org/app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			newTag: "1.2.3",
			want:   "ghcr.io/org/app:1.2.3",
		},
		{
			name:    "empty ref fails",
			rawRef:  "",
			newTag:  "1.0",
			wantErr: true,
		},
		{
			name:    "empty tag fails",
			rawRef:  "postgres:17",
			newTag:  "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReplaceTag(tc.rawRef, tc.newTag)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for ReplaceTag(%q, %q), got %q", tc.rawRef, tc.newTag, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReplaceTag(%q, %q) unexpected error: %v", tc.rawRef, tc.newTag, err)
			}
			if got != tc.want {
				t.Fatalf("ReplaceTag(%q, %q) = %q, want %q", tc.rawRef, tc.newTag, got, tc.want)
			}
		})
	}
}

func TestClientListTagsAndDiscoverLatestTag_OfflineRegistry(t *testing.T) {
	regHandler := registry.New()
	var listCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/tags/list") {
			listCalls.Add(1)
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	cfg := v1.ConfigFile{OS: "linux", Architecture: "amd64"}
	baseRef := pushTestImage(t, srv.URL, "library/postgres:17.1-alpine", cfg)
	pushTestImage(t, srv.URL, "library/postgres:17.4-alpine", cfg)
	pushTestImage(t, srv.URL, "library/postgres:18.0-bookworm", cfg)
	pushTestImage(t, srv.URL, "library/postgres:18.1-alpine", cfg)
	pushTestImage(t, srv.URL, "library/postgres:19.0-rc1-alpine", cfg)
	pushTestImage(t, srv.URL, "library/postgres:latest", cfg)

	host := strings.TrimPrefix(srv.URL, "http://")
	client, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		NoCache:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. ListTags returns pushed tags
	tags, err := client.ListTags(ctx, baseRef)
	if err != nil {
		t.Fatalf("ListTags failed: %v", err)
	}
	if len(tags) != 6 {
		t.Fatalf("expected 6 tags, got %v", tags)
	}

	// 2. DiscoverLatestTag picks 18.1-alpine while preserving host:port
	newRef, found, err := client.DiscoverLatestTag(ctx, baseRef)
	if err != nil {
		t.Fatalf("DiscoverLatestTag failed: %v", err)
	}
	wantRef := host + "/library/postgres:18.1-alpine"
	if !found || newRef != wantRef {
		t.Fatalf("DiscoverLatestTag(%q) = (%q, %v), want (%q, true)", baseRef, newRef, found, wantRef)
	}

	// 2b. DiscoverLatestTag on repo:tag@sha256:... strips old digest and picks 18.1-alpine
	pinnedRef := baseRef + "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	newFromPinned, foundPinned, err := client.DiscoverLatestTag(ctx, pinnedRef)
	if err != nil {
		t.Fatalf("DiscoverLatestTag(pinned) failed: %v", err)
	}
	if !foundPinned || newFromPinned != wantRef {
		t.Fatalf("DiscoverLatestTag(%q) = (%q, %v), want (%q, true)", pinnedRef, newFromPinned, foundPinned, wantRef)
	}

	// 3. DiscoverLatestTag on newest tag returns found=false, err=nil
	newRef, found, err = client.DiscoverLatestTag(ctx, wantRef)
	if err != nil || found || newRef != "" {
		t.Fatalf("expected already-newest to return (\"\", false, nil), got (%q, %v, %v)", newRef, found, err)
	}

	// 4. Non-semver refs (:latest, untagged, digest-only, CalVer) skip registry calls cleanly
	callsBefore := listCalls.Load()
	skipRefs := []string{
		host + "/library/postgres:latest",
		host + "/library/postgres",
		host + "/library/postgres@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		host + "/library/ubuntu:24.04",
	}
	for _, r := range skipRefs {
		gotRef, ok, err := client.DiscoverLatestTag(ctx, r)
		if err != nil || ok || gotRef != "" {
			t.Fatalf("DiscoverLatestTag(%q) = (%q, %v, %v), want (\"\", false, nil)", r, gotRef, ok, err)
		}
	}
	if listCalls.Load() != callsBefore {
		t.Fatalf("expected non-semver refs to make 0 registry /tags/list calls, got %d", listCalls.Load()-callsBefore)
	}
}

func TestClientListTagsAndDiscoverLatestTag_ErrorFormatting(t *testing.T) {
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

	validRef := pushTestImage(t, srv.URL, "org/app:1.0.0", v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	host := strings.TrimPrefix(srv.URL, "http://")

	client, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		NoCache:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 1. 404 Not Found on unknown repo
	_, _, err = client.DiscoverLatestTag(ctx, host+"/org/missing:1.0.0")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected formatted 404 error, got: %v", err)
	}

	// 2. 401 Unauthorized
	forceStatus.Store(http.StatusUnauthorized)
	_, err = client.ListTags(ctx, validRef)
	if err == nil || !strings.Contains(err.Error(), "docker login") || !strings.Contains(err.Error(), host) {
		t.Fatalf("expected formatted 401 error naming registry and docker login, got: %v", err)
	}

	// 3. 429 Too Many Requests
	forceStatus.Store(http.StatusTooManyRequests)
	_, _, err = client.DiscoverLatestTag(ctx, validRef)
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "100") {
		t.Fatalf("expected formatted 429 error, got: %v", err)
	}
}
