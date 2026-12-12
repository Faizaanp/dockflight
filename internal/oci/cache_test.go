package oci

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/faizaanp/dockflight/internal/diff"
)

func TestPlatformParseAndDefault(t *testing.T) {
	def := DefaultPlatform()
	if def.OS != "linux" {
		t.Fatalf("DefaultPlatform().OS = %q, want linux (never windows/darwin)", def.OS)
	}
	if def.Arch != runtime.GOARCH {
		t.Fatalf("DefaultPlatform().Arch = %q, want %q", def.Arch, runtime.GOARCH)
	}
	if runtime.GOARCH == "arm64" && def.Variant != "v8" {
		t.Fatalf("DefaultPlatform().Variant = %q, want v8 on arm64", def.Variant)
	}

	p, err := ParsePlatform("linux/arm64")
	if err != nil || p.OS != "linux" || p.Arch != "arm64" || p.Variant != "v8" {
		t.Fatalf("ParsePlatform(linux/arm64) = %+v, err=%v", p, err)
	}
	if got := FormatPlatform(p); got != "linux/arm64" {
		t.Fatalf("FormatPlatform(linux/arm64/v8) = %q, want linux/arm64", got)
	}

	pArm64V7, err := ParsePlatform("linux/arm64/v7")
	if err != nil || pArm64V7.OS != "linux" || pArm64V7.Arch != "arm64" || pArm64V7.Variant != "v7" {
		t.Fatalf("ParsePlatform(linux/arm64/v7) = %+v, err=%v", pArm64V7, err)
	}
	if got := FormatPlatform(pArm64V7); got != "linux/arm64/v7" {
		t.Fatalf("FormatPlatform(linux/arm64/v7) = %q, want linux/arm64/v7", got)
	}

	pArm, err := ParsePlatform("linux/arm/v7")
	if err != nil || pArm.OS != "linux" || pArm.Arch != "arm" || pArm.Variant != "v7" {
		t.Fatalf("ParsePlatform(linux/arm/v7) = %+v, err=%v", pArm, err)
	}
	if got := FormatPlatform(pArm); got != "linux/arm/v7" {
		t.Fatalf("FormatPlatform(linux/arm/v7) = %q, want linux/arm/v7", got)
	}

	for _, bad := range []string{"", "linux", "linux/", "/amd64", "linux/arm64/", "linux/amd64/v1/extra"} {
		if _, err := ParsePlatform(bad); err == nil {
			t.Errorf("ParsePlatform(%q) expected error, got nil", bad)
		}
	}
}

func TestAtomicDigestCache(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, false)

	idxEntry := CachedIndexResolution{
		IsMultiArch:       true,
		ManifestDigest:    "sha256:aaaa",
		PlatformSupported: true,
		Available:         []diff.PlatformSpec{{OS: "linux", Arch: "amd64"}},
	}
	if err := c.PutIndex("sha256:1111", diff.PlatformSpec{OS: "linux", Arch: "amd64"}, idxEntry); err != nil {
		t.Fatal(err)
	}
	gotIdx, ok := c.GetIndex("sha256:1111", diff.PlatformSpec{OS: "linux", Arch: "amd64"})
	if !ok || gotIdx.ManifestDigest != "sha256:aaaa" || !gotIdx.IsMultiArch || !gotIdx.PlatformSupported {
		t.Fatalf("GetIndex miss or mismatch: %+v, ok=%v", gotIdx, ok)
	}

	// Different platform must not collide
	if _, ok := c.GetIndex("sha256:1111", diff.PlatformSpec{OS: "linux", Arch: "arm64", Variant: "v8"}); ok {
		t.Fatalf("expected GetIndex miss for different platform")
	}

	payload := []byte(`{"os":"linux","architecture":"amd64"}`)
	if err := c.PutConfig("sha256:aaaa", payload); err != nil {
		t.Fatal(err)
	}
	gotCfg, ok := c.GetConfig("sha256:aaaa")
	if !ok || string(gotCfg) != string(payload) {
		t.Fatalf("GetConfig mismatch: %q, ok=%v", string(gotCfg), ok)
	}
}

func TestDiskCacheDisabledAndConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	disabled := NewDiskCache(dir, true)

	if err := disabled.PutIndex("sha256:1111", diff.PlatformSpec{OS: "linux", Arch: "amd64"}, CachedIndexResolution{ManifestDigest: "sha256:aaaa"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := disabled.GetIndex("sha256:1111", diff.PlatformSpec{OS: "linux", Arch: "amd64"}); ok {
		t.Fatalf("disabled cache should never hit on GetIndex")
	}
	if err := disabled.PutConfig("sha256:aaaa", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := disabled.GetConfig("sha256:aaaa"); ok {
		t.Fatalf("disabled cache should never hit on GetConfig")
	}

	// Concurrent writes to same immutable content-addressed key must succeed cleanly
	c := NewDiskCache(dir, false)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.PutConfig("sha256:concurrent", []byte(`{"os":"linux","architecture":"amd64"}`)); err != nil {
				t.Errorf("concurrent PutConfig failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if got, ok := c.GetConfig("sha256:concurrent"); !ok || len(got) == 0 {
		t.Fatalf("expected GetConfig hit after concurrent writes, ok=%v", ok)
	}
}

func TestDiskCacheRejectsPoisonedBlob(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, false)

	payload := []byte(`{"os":"linux","architecture":"amd64"}`)
	sum := sha256.Sum256(payload)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	if err := c.PutVerifiedBlob("config", digest, payload); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.GetVerifiedBlob("config", digest); !ok || string(got) != string(payload) {
		t.Fatalf("expected verified hit, ok=%v got=%q", ok, string(got))
	}

	// Simulate an attacker overwriting the cached file with crafted bytes.
	poisonPath := filepath.Join(dir, "config", cacheKey(digest)+".json")
	if err := os.WriteFile(poisonPath, []byte(`{"os":"linux","architecture":"amd64","config":{"User":"0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if got, ok := c.GetVerifiedBlob("config", digest); ok || got != nil {
		t.Fatalf("expected poisoned cache blob to be rejected, got ok=%v payload=%q", ok, string(got))
	}
	if _, err := os.Stat(poisonPath); !os.IsNotExist(err) {
		t.Fatalf("expected poisoned cache file to be deleted on mismatch, stat err=%v", err)
	}
}
