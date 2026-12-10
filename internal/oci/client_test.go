package oci

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

func pushTestImage(t *testing.T, srvURL, repoTag string, cfg v1.ConfigFile) string {
	t.Helper()
	img, err := mutate.ConfigFile(empty.Image, &cfg)
	if err != nil {
		t.Fatal(err)
	}
	host := strings.TrimPrefix(srvURL, "http://")
	ref, err := name.ParseReference(host + "/" + repoTag)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	return host + "/" + repoTag
}

func pushTestMultiArchIndex(t *testing.T, srvURL, repoTag string, platforms []v1.Platform) string {
	t.Helper()
	var adds []mutate.IndexAddendum
	for _, p := range platforms {
		img, err := mutate.ConfigFile(empty.Image, &v1.ConfigFile{
			OS:           p.OS,
			Architecture: p.Architecture,
			Variant:      p.Variant,
			Config:       v1.Config{Env: []string{"APP_ARCH=" + p.Architecture}},
		})
		if err != nil {
			t.Fatal(err)
		}
		pCopy := p
		adds = append(adds, mutate.IndexAddendum{
			Add: img,
			Descriptor: v1.Descriptor{
				Platform: &pCopy,
			},
		})
	}
	idx := mutate.IndexMediaType(mutate.AppendManifests(empty.Index, adds...), types.OCIImageIndex)
	host := strings.TrimPrefix(srvURL, "http://")
	ref, err := name.ParseReference(host + "/" + repoTag)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(ref, idx); err != nil {
		t.Fatal(err)
	}
	return host + "/" + repoTag
}

func TestClientHeadFallback405And501CacheAndSingleflight(t *testing.T) {
	regHandler := registry.New()
	var headStatus atomic.Int32
	var headCount atomic.Int32
	var getManifests atomic.Int32
	var holdFirstGet atomic.Bool
	firstGetStarted := make(chan struct{})
	releaseFirstGet := make(chan struct{})
	var signalOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			headCount.Add(1)
			if st := int(headStatus.Load()); st != 0 {
				w.WriteHeader(st)
				return
			}
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/manifests/") {
			n := getManifests.Add(1)
			if holdFirstGet.Load() && n == 1 {
				signalOnce.Do(func() { close(firstGetStarted) })
				select {
				case <-releaseFirstGet:
				case <-time.After(2 * time.Second):
				}
			}
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	ref := pushTestImage(t, srv.URL, "library/postgres:18", v1.ConfigFile{
		OS:           "linux",
		Architecture: "amd64",
		Config:       v1.Config{Env: []string{"PGDATA=/var/lib/postgresql/18/docker"}},
	})

	// 1. Test 405 HEAD fallback to GET + concurrent singleflight deduplication (NoCache to force network path)
	headStatus.Store(http.StatusMethodNotAllowed)
	getManifests.Store(0)
	holdFirstGet.Store(true)

	sfClient, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		NoCache:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 6
	var wg sync.WaitGroup
	wg.Add(workers)
	go func() {
		defer wg.Done()
		snap, err := sfClient.FetchSnapshot(context.Background(), ref)
		if err != nil {
			t.Errorf("FetchSnapshot failed: %v", err)
			return
		}
		if snap.Env["PGDATA"] != "/var/lib/postgresql/18/docker" {
			t.Errorf("unexpected PGDATA: %q", snap.Env["PGDATA"])
		}
	}()

	<-firstGetStarted
	for i := 1; i < workers; i++ {
		go func() {
			defer wg.Done()
			snap, err := sfClient.FetchSnapshot(context.Background(), ref)
			if err != nil {
				t.Errorf("concurrent FetchSnapshot failed: %v", err)
				return
			}
			if snap.Source != "remote" {
				t.Errorf("expected Source=remote, got %q", snap.Source)
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(releaseFirstGet)
	wg.Wait()

	if gets := getManifests.Load(); gets != 1 {
		t.Fatalf("expected singleflight to coalesce into 1 manifest GET, got %d", gets)
	}

	// 2. Test 501 Not Implemented HEAD fallback to GET + populate disk cache
	holdFirstGet.Store(false)
	headStatus.Store(http.StatusNotImplemented)
	headCount.Store(0)
	getManifests.Store(0)

	cacheDir := t.TempDir()
	client501, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap501, err := client501.FetchSnapshot(context.Background(), ref)
	if err != nil {
		t.Fatalf("501 fallback FetchSnapshot failed: %v", err)
	}
	if snap501.Source != "remote" || headCount.Load() != 1 || getManifests.Load() != 1 {
		t.Fatalf("expected 501 fallback (1 HEAD + 1 GET, remote), got src=%q head=%d gets=%d", snap501.Source, headCount.Load(), getManifests.Load())
	}

	// 3. Warm cache hit on fresh client with HEAD enabled -> 1 HEAD, 0 manifest GETs, Source == "cache"
	headStatus.Store(0)
	headCount.Store(0)
	getManifests.Store(0)
	client2, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := client2.FetchSnapshot(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if snap2.Source != "cache" || headCount.Load() != 1 || getManifests.Load() != 0 {
		t.Fatalf("expected warm cache hit (source=cache, 1 HEAD, 0 GETs), got source=%q head=%d gets=%d", snap2.Source, headCount.Load(), getManifests.Load())
	}
	if snap2.Env["PGDATA"] != "/var/lib/postgresql/18/docker" {
		t.Fatalf("warm cache snapshot lost PGDATA: %q", snap2.Env["PGDATA"])
	}
}

func TestClientMultiArchAndPlatformDropped(t *testing.T) {
	regHandler := registry.New()
	var getManifests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/manifests/") {
			getManifests.Add(1)
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	// Multi-arch index with linux/amd64 and an attestation/unknown entry (should be skipped)
	multiRef := pushTestMultiArchIndex(t, srv.URL, "myorg/app:v2", []v1.Platform{
		{OS: "linux", Architecture: "amd64"},
		{OS: "unknown", Architecture: "unknown"},
	})

	cacheDir := t.TempDir()
	armClient, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"},
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := armClient.FetchSnapshot(context.Background(), multiRef)
	if err != nil {
		t.Fatalf("FetchSnapshot failed: %v", err)
	}
	if !snap.IsMultiArch || snap.PlatformSupported {
		t.Fatalf("expected IsMultiArch=true and PlatformSupported=false, got multi=%v supported=%v", snap.IsMultiArch, snap.PlatformSupported)
	}
	if len(snap.AvailablePlatforms) != 1 || snap.AvailablePlatforms[0].OS != "linux" || snap.AvailablePlatforms[0].Arch != "amd64" {
		t.Fatalf("expected unknown/unknown skipped and [linux/amd64] available, got %+v", snap.AvailablePlatforms)
	}

	// Second lookup should hit cached negative index resolution with 0 manifest GETs
	getManifests.Store(0)
	snapCached, err := armClient.FetchSnapshot(context.Background(), multiRef)
	if err != nil {
		t.Fatal(err)
	}
	if snapCached.Source != "cache" || snapCached.PlatformSupported || getManifests.Load() != 0 {
		t.Fatalf("expected cached dropped-platform hit with 0 GETs, got src=%q supported=%v gets=%d", snapCached.Source, snapCached.PlatformSupported, getManifests.Load())
	}

	// Matching platform on multi-arch index succeeds
	amdClient, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		CacheDir: cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	amdSnap, err := amdClient.FetchSnapshot(context.Background(), multiRef)
	if err != nil {
		t.Fatal(err)
	}
	if !amdSnap.PlatformSupported || amdSnap.Env["APP_ARCH"] != "amd64" {
		t.Fatalf("expected supported linux/amd64 snapshot, got supported=%v env=%v", amdSnap.PlatformSupported, amdSnap.Env)
	}

	// Single-platform variant mismatch in finalizeImage
	armV7Ref := pushTestImage(t, srv.URL, "myorg/armv7:1.0", v1.ConfigFile{
		OS:           "linux",
		Architecture: "arm",
		Variant:      "v7",
	})
	armV6Client, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "arm", Variant: "v6"},
		NoCache:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	v6Snap, err := armV6Client.FetchSnapshot(context.Background(), armV7Ref)
	if err != nil {
		t.Fatal(err)
	}
	if v6Snap.PlatformSupported {
		t.Fatalf("expected PlatformSupported=false when config variant v7 != target variant v6")
	}
}

func TestClientActionableRegistryErrors(t *testing.T) {
	regHandler := registry.New()
	var forceStatus atomic.Int32
	var failBlobOnly atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failBlobOnly.Load() && strings.Contains(r.URL.Path, "/blobs/") {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if st := int(forceStatus.Load()); st != 0 && !failBlobOnly.Load() {
			w.WriteHeader(st)
			return
		}
		regHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	validRef := pushTestImage(t, srv.URL, "library/app:1.0", v1.ConfigFile{
		OS:           "linux",
		Architecture: "amd64",
	})
	host := strings.TrimPrefix(srv.URL, "http://")

	client, err := NewClient(ClientOptions{
		Platform: diff.PlatformSpec{OS: "linux", Arch: "amd64"},
		NoCache:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 404 Not Found
	_, err = client.FetchSnapshot(context.Background(), host+"/library/postgres:does-not-exist")
	if err == nil || !strings.Contains(err.Error(), "does-not-exist") || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected actionable 404 naming missing tag, got: %v", err)
	}

	// 2. 401 Unauthorized
	forceStatus.Store(http.StatusUnauthorized)
	_, err = client.FetchSnapshot(context.Background(), validRef)
	if err == nil || !strings.Contains(err.Error(), "docker login") || !strings.Contains(err.Error(), host) {
		t.Fatalf("expected actionable 401 naming registry and docker login, got: %v", err)
	}

	// 3. 429 Too Many Requests
	forceStatus.Store(http.StatusTooManyRequests)
	_, err = client.FetchSnapshot(context.Background(), validRef)
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "100") || !strings.Contains(err.Error(), "200") {
		t.Fatalf("expected actionable 429 citing Docker Hub limits, got: %v", err)
	}

	// 4. 429 on RawConfigFile() blob fetch wrapped in finalizeImage
	forceStatus.Store(0)
	failBlobOnly.Store(true)
	_, err = client.FetchSnapshot(context.Background(), validRef)
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected RawConfigFile 429 error wrapped with FormatRegistryError, got: %v", err)
	}

	// 5. http:// scheme ref returns clean actionable hint (no dead-end Go API hint)
	_, err = client.FetchSnapshot(context.Background(), "http://registry.example.com/app:1.0")
	if err == nil || !strings.Contains(err.Error(), "omit the http://") || strings.Contains(err.Error(), "name.Insecure") {
		t.Fatalf("expected clean scheme error for http:// ref, got: %v", err)
	}
}
