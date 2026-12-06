package oci

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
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

func BenchmarkFetchSnapshotWarmCache(b *testing.B) {
	regHandler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{
		OS:           "linux",
		Architecture: "amd64",
		Config: v1.Config{
			User:       "postgres",
			Env:        []string{"PGDATA=/var/lib/postgresql/18/docker"},
			Entrypoint: []string{"docker-entrypoint.sh"},
			Cmd:        []string{"postgres"},
			Volumes:    map[string]struct{}{"/var/lib/postgresql": {}},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	rawRef := host + "/library/postgres:18"
	ref, err := name.ParseReference(rawRef)
	if err != nil {
		b.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		b.Fatal(err)
	}

	client, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		CacheDir: b.TempDir(),
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()

	// Warm the disk cache once before timing HEAD-only warm cache hits.
	warmSnap, err := client.FetchSnapshot(ctx, rawRef)
	if err != nil {
		b.Fatal(err)
	}
	if warmSnap.Source != "remote" {
		b.Fatalf("expected initial fetch source=remote, got %q", warmSnap.Source)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap, err := client.FetchSnapshot(ctx, rawRef)
		if err != nil {
			b.Fatal(err)
		}
		if snap.Source != "cache" {
			b.Fatalf("expected warm cache hit, got source=%q", snap.Source)
		}
	}
}
