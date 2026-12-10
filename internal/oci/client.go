package oci

import (
	"bytes"
	"context"
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"golang.org/x/sync/singleflight"

	"github.com/faizaanp/dockflight/internal/diff"
)

// ClientOptions configures the OCI registry metadata client.
type ClientOptions struct {
	Platform  diff.PlatformSpec
	CacheDir  string
	NoCache   bool
	UserAgent string
	Transport http.RoundTripper
}

// SnapshotFetcher abstracts OCI image metadata fetching for CLI and tests.
type SnapshotFetcher interface {
	FetchSnapshot(ctx context.Context, rawRef string) (*diff.ImageSnapshot, error)
}

// Client fetches layer-free OCI config snapshots using a shared remote.Puller,
// singleflight request deduplication, HEAD-first digest lookup, and an atomic disk cache.
type Client struct {
	puller   *remote.Puller
	platform diff.PlatformSpec
	cache    *DiskCache
	sf       singleflight.Group
}

var _ SnapshotFetcher = (*Client)(nil)

// NewClient constructs a Client with one shared *remote.Puller for connection and token reuse.
func NewClient(opts ClientOptions) (*Client, error) {
	plat := opts.Platform
	if plat.OS == "" {
		plat = DefaultPlatform()
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = "dockflight/v0.3.0"
	}
	rOpts := []remote.Option{
		remote.WithAuthFromKeychain(authn.DefaultKeychain),
		remote.WithUserAgent(ua),
		remote.WithPlatform(v1.Platform{OS: plat.OS, Architecture: plat.Arch, Variant: plat.Variant}),
	}
	if opts.Transport != nil {
		rOpts = append(rOpts, remote.WithTransport(opts.Transport))
	}
	puller, err := remote.NewPuller(rOpts...)
	if err != nil {
		return nil, err
	}
	return &Client{
		puller:   puller,
		platform: plat,
		cache:    NewDiskCache(opts.CacheDir, opts.NoCache),
	}, nil
}

// FetchSnapshot fetches or loads from cache the OCI ImageSnapshot for rawRef.
func (c *Client) FetchSnapshot(ctx context.Context, rawRef string) (*diff.ImageSnapshot, error) {
	val, err, _ := c.sf.Do(rawRef+"|"+FormatPlatform(c.platform), func() (any, error) {
		return c.fetchOnce(ctx, rawRef)
	})
	if err != nil {
		return nil, err
	}
	return val.(*diff.ImageSnapshot), nil
}

func (c *Client) fetchOnce(ctx context.Context, rawRef string) (*diff.ImageSnapshot, error) {
	ref, err := name.ParseReference(rawRef)
	if err != nil {
		return nil, FormatRegistryError(rawRef, nil, err)
	}

	var rootDigest string
	var gotDesc *remote.Descriptor
	headDesc, err := c.puller.Head(ctx, ref)
	if err != nil {
		if !IsHeadUnsupported(err) {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
		gotDesc, err = c.puller.Get(ctx, ref)
		if err != nil {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
		rootDigest = gotDesc.Digest.String()
	} else {
		rootDigest = headDesc.Digest.String()
	}

	// Check immutable content-addressed cache first!
	if idxRes, ok := c.cache.GetIndex(rootDigest, c.platform); ok {
		if !idxRes.PlatformSupported {
			snap := SnapshotFromConfigFile(rawRef, &v1.ConfigFile{}, c.platform)
			snap.IndexDigest = rootDigest
			snap.IsMultiArch = idxRes.IsMultiArch
			snap.PlatformSupported = false
			snap.AvailablePlatforms = idxRes.Available
			snap.Source = "cache"
			return snap, nil
		}
		if rawCfg, okCfg := c.cache.GetConfig(idxRes.ManifestDigest); okCfg {
			cf, parseErr := v1.ParseConfigFile(bytes.NewReader(rawCfg))
			if parseErr == nil {
				snap := SnapshotFromConfigFile(rawRef, cf, c.platform)
				snap.IndexDigest = rootDigest
				snap.ManifestDigest = idxRes.ManifestDigest
				snap.IsMultiArch = idxRes.IsMultiArch
				snap.PlatformSupported = true
				snap.AvailablePlatforms = idxRes.Available
				snap.Source = "cache"
				return snap, nil
			}
		}
	}

	if gotDesc == nil {
		gotDesc, err = c.puller.Get(ctx, ref)
		if err != nil {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
	}

	if gotDesc.MediaType.IsIndex() {
		idx, err := gotDesc.ImageIndex()
		if err != nil {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
		im, err := idx.IndexManifest()
		if err != nil {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
		var available []diff.PlatformSpec
		var matched *v1.Descriptor
		for i := range im.Manifests {
			m := &im.Manifests[i]
			if m.Platform == nil || m.Platform.OS == "unknown" || m.Platform.OS == "" {
				continue // skip cosign/attestation manifests
			}
			available = append(available, diff.PlatformSpec{
				OS: m.Platform.OS, Arch: m.Platform.Architecture, Variant: m.Platform.Variant,
			})
			if m.Platform.OS == c.platform.OS && m.Platform.Architecture == c.platform.Arch &&
				(c.platform.Variant == "" || m.Platform.Variant == "" || m.Platform.Variant == c.platform.Variant) {
				if matched == nil || (c.platform.Variant != "" && m.Platform.Variant == c.platform.Variant) {
					matched = m
				}
			}
		}
		if matched == nil {
			_ = c.cache.PutIndex(rootDigest, c.platform, CachedIndexResolution{
				IsMultiArch: true, PlatformSupported: false, Available: available,
			})
			snap := SnapshotFromConfigFile(rawRef, &v1.ConfigFile{}, c.platform)
			snap.IndexDigest = rootDigest
			snap.IsMultiArch = true
			snap.PlatformSupported = false
			snap.AvailablePlatforms = available
			snap.Source = "remote"
			return snap, nil
		}
		img, err := idx.Image(matched.Digest)
		if err != nil {
			return nil, FormatRegistryError(rawRef, ref, err)
		}
		return c.finalizeImage(rawRef, ref, rootDigest, matched.Digest.String(), true, available, img)
	}

	img, err := gotDesc.Image()
	if err != nil {
		return nil, FormatRegistryError(rawRef, ref, err)
	}
	return c.finalizeImage(rawRef, ref, rootDigest, rootDigest, false, nil, img)
}

func (c *Client) finalizeImage(rawRef string, ref name.Reference, rootDigest, manifestDigest string, isMulti bool, avail []diff.PlatformSpec, img v1.Image) (*diff.ImageSnapshot, error) {
	rawCfg, err := img.RawConfigFile()
	if err != nil {
		return nil, FormatRegistryError(rawRef, ref, err)
	}
	cf, err := v1.ParseConfigFile(bytes.NewReader(rawCfg))
	if err != nil {
		return nil, FormatRegistryError(rawRef, ref, err)
	}
	if len(avail) == 0 {
		avail = []diff.PlatformSpec{{OS: cf.OS, Arch: cf.Architecture, Variant: cf.Variant}}
	}
	supported := cf.OS == c.platform.OS && cf.Architecture == c.platform.Arch &&
		(c.platform.Variant == "" || cf.Variant == "" || cf.Variant == c.platform.Variant)
	_ = c.cache.PutIndex(rootDigest, c.platform, CachedIndexResolution{
		IsMultiArch: isMulti, ManifestDigest: manifestDigest, PlatformSupported: supported, Available: avail,
	})
	_ = c.cache.PutConfig(manifestDigest, rawCfg)

	snap := SnapshotFromConfigFile(rawRef, cf, c.platform)
	snap.IndexDigest = rootDigest
	snap.ManifestDigest = manifestDigest
	snap.IsMultiArch = isMulti
	snap.PlatformSupported = supported
	snap.AvailablePlatforms = avail
	snap.Source = "remote"
	return snap, nil
}
