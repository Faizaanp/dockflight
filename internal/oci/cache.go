package oci

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

// MaxCacheFilesPerBucket bounds cache directory growth so shared/CI caches stay bounded.
const MaxCacheFilesPerBucket = 2000

// CachedIndexResolution stores the immutable platform resolution for an index/manifest digest.
type CachedIndexResolution struct {
	IsMultiArch       bool                `json:"is_multi_arch"`
	ManifestDigest    string              `json:"manifest_digest"`
	ConfigDigest      string              `json:"config_digest,omitempty"`
	PlatformSupported bool                `json:"platform_supported"`
	Available         []diff.PlatformSpec `json:"available"`
}

// DiskCache caches immutable content-addressed OCI manifests and image config JSONs.
// Tag -> digest mappings are never cached on disk across invocations.
type DiskCache struct {
	dir      string
	disabled bool
}

// NewDiskCache constructs a DiskCache rooted at dir (or os.UserCacheDir()/dockflight when empty).
func NewDiskCache(dir string, disabled bool) *DiskCache {
	if dir == "" {
		if base, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(base, "dockflight")
		}
	}
	return &DiskCache{dir: dir, disabled: disabled || dir == ""}
}

func cacheKey(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func matchesSHA256(expectedDigest string, data []byte) bool {
	if !strings.HasPrefix(expectedDigest, "sha256:") {
		return false
	}
	wantHex := strings.TrimPrefix(expectedDigest, "sha256:")
	if len(wantHex) != 64 {
		return false
	}
	sum := sha256.Sum256(data)
	return strings.EqualFold(hex.EncodeToString(sum[:]), wantHex)
}

func atomicWriteFile(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		os.Remove(tmpName)
		// Content-addressed target is immutable: if another goroutine/process wrote it first on Windows, succeed cleanly.
		if _, statErr := os.Stat(dst); statErr == nil || errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	pruneBucketIfNeeded(dir)
	return nil
}

func pruneBucketIfNeeded(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= MaxCacheFilesPerBucket {
		return
	}
	type fileAge struct {
		path string
		mod  int64
	}
	files := make([]fileAge, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, fileAge{
				path: filepath.Join(dir, e.Name()),
				mod:  info.ModTime().UnixNano(),
			})
		}
	}
	if len(files) <= MaxCacheFilesPerBucket {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].mod < files[j].mod
	})
	// Evict oldest 10% to amortize directory scans.
	evict := len(files) - (MaxCacheFilesPerBucket * 9 / 10)
	for i := 0; i < evict && i < len(files); i++ {
		_ = os.Remove(files[i].path)
	}
}

// GetVerifiedBlob reads a content-addressed blob from bucket and cryptographically
// verifies its SHA-256 digest against expectedDigest. If the bytes do not match,
// the tampered/corrupted file is removed and (nil, false) is returned.
func (c *DiskCache) GetVerifiedBlob(bucket, expectedDigest string) ([]byte, bool) {
	if c.disabled || bucket == "" || !strings.HasPrefix(expectedDigest, "sha256:") {
		return nil, false
	}
	p := filepath.Join(c.dir, bucket, cacheKey(expectedDigest)+".json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	if !matchesSHA256(expectedDigest, b) {
		_ = os.Remove(p)
		return nil, false
	}
	return b, true
}

// PutVerifiedBlob atomically writes a content-addressed blob only if its bytes match expectedDigest.
func (c *DiskCache) PutVerifiedBlob(bucket, expectedDigest string, data []byte) error {
	if c.disabled || bucket == "" || !strings.HasPrefix(expectedDigest, "sha256:") {
		return nil
	}
	if !matchesSHA256(expectedDigest, data) {
		return nil
	}
	return atomicWriteFile(filepath.Join(c.dir, bucket, cacheKey(expectedDigest)+".json"), data)
}

// GetIndex looks up a cached index resolution by root index digest and target platform.
func (c *DiskCache) GetIndex(indexDigest string, p diff.PlatformSpec) (CachedIndexResolution, bool) {
	if c.disabled || indexDigest == "" {
		return CachedIndexResolution{}, false
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "index", cacheKey(indexDigest, p.OS, p.Arch, p.Variant)+".json"))
	if err != nil {
		return CachedIndexResolution{}, false
	}
	var res CachedIndexResolution
	if err := json.Unmarshal(b, &res); err != nil {
		return CachedIndexResolution{}, false
	}
	return res, true
}

// PutIndex atomically persists an immutable index resolution record.
func (c *DiskCache) PutIndex(indexDigest string, p diff.PlatformSpec, res CachedIndexResolution) error {
	if c.disabled || indexDigest == "" {
		return nil
	}
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(c.dir, "index", cacheKey(indexDigest, p.OS, p.Arch, p.Variant)+".json"), b)
}

// GetConfig looks up raw OCI ConfigFile JSON bytes by config digest, verifying SHA-256 when digest is a 64-hex sha256.
func (c *DiskCache) GetConfig(digest string) ([]byte, bool) {
	if c.disabled || digest == "" {
		return nil, false
	}
	p := filepath.Join(c.dir, "config", cacheKey(digest)+".json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	if strings.HasPrefix(digest, "sha256:") && len(strings.TrimPrefix(digest, "sha256:")) == 64 {
		if !matchesSHA256(digest, b) {
			_ = os.Remove(p)
			return nil, false
		}
	}
	return b, true
}

// PutConfig atomically persists raw OCI ConfigFile JSON bytes under its digest.
func (c *DiskCache) PutConfig(digest string, rawJSON []byte) error {
	if c.disabled || digest == "" {
		return nil
	}
	return atomicWriteFile(filepath.Join(c.dir, "config", cacheKey(digest)+".json"), rawJSON)
}
