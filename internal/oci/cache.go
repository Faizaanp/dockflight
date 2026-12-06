package oci

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/faizaanp/dockflight/internal/diff"
)

// CachedIndexResolution stores the immutable platform resolution for an index/manifest digest.
type CachedIndexResolution struct {
	IsMultiArch       bool                `json:"is_multi_arch"`
	ManifestDigest    string              `json:"manifest_digest"`
	PlatformSupported bool                `json:"platform_supported"`
	Available         []diff.PlatformSpec `json:"available"`
}

// DiskCache caches immutable content-addressed OCI index resolutions and image config JSONs.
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
	return nil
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

// GetConfig looks up raw OCI ConfigFile JSON bytes by platform manifest digest.
func (c *DiskCache) GetConfig(manifestDigest string) ([]byte, bool) {
	if c.disabled || manifestDigest == "" {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(c.dir, "config", cacheKey(manifestDigest)+".json"))
	if err != nil {
		return nil, false
	}
	return b, true
}

// PutConfig atomically persists raw OCI ConfigFile JSON bytes under its manifest digest.
func (c *DiskCache) PutConfig(manifestDigest string, rawJSON []byte) error {
	if c.disabled || manifestDigest == "" {
		return nil
	}
	return atomicWriteFile(filepath.Join(c.dir, "config", cacheKey(manifestDigest)+".json"), rawJSON)
}
