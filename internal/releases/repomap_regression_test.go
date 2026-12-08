package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

func TestResolveGitHubRepoRejectsDotSegments(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	var seenPaths []string
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		if r.URL.Path == "/repos/redis/redis/releases" {
			_ = json.NewEncoder(w).Encode([]ghRelease{
				{
					TagName: "v7.4.0",
					HTMLURL: "https://github.com/redis/redis/releases/tag/v7.4.0",
					Body:    "Breaking change: redis config updated.",
				},
			})
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cases := []struct {
		name     string
		repo     string
		source   string
		wantRepo string
		wantOK   bool
	}{
		{"dotdot_repo", "org/app", "https://github.com/owner/..", "", false},
		{"dot_repo", "org/app", "https://github.com/owner/.", "", false},
		{"dotdot_owner", "org/app", "https://github.com/../repo", "", false},
		{"encoded_dotdot_repo", "org/app", "https://github.com/owner/%2e%2e", "", false},
		{"dotdot_falls_back_to_curated", "library/redis", "https://github.com/owner/..", "redis/redis", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := &diff.ImageSnapshot{
				Repository: tc.repo,
				Tag:        "v7.4.0",
				Labels:     map[string]string{"org.opencontainers.image.source": tc.source},
			}
			gotRepo, gotOK := ResolveGitHubRepo(snap)
			if gotRepo != tc.wantRepo || gotOK != tc.wantOK {
				t.Errorf("ResolveGitHubRepo(%q) = (%q, %v), want (%q, %v)", tc.source, gotRepo, gotOK, tc.wantRepo, tc.wantOK)
			}
		})
	}

	// Also prove end-to-end that Scanner.Scan does not send GET /repos/owner/../releases (or /repos/releases after mux normalization)
	sc := NewScanner(ScannerOptions{APIBaseURL: srv.URL})
	_ = sc.Scan(context.Background(),
		&diff.ImageSnapshot{Ref: "org/app:1.0", Repository: "org/app", Tag: "1.0"},
		&diff.ImageSnapshot{
			Ref:        "org/app:2.0",
			Repository: "org/app",
			Tag:        "2.0",
			Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/owner/.."},
		},
		&diff.ServiceSpec{Name: "app"},
	)
	if len(seenPaths) > 0 {
		t.Fatalf("expected 0 HTTP requests for dot-segment source URL, got paths: %v", seenPaths)
	}
}
