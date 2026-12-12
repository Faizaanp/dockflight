package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Inspector abstracts local container daemon image inspection (Docker/Podman)
// without importing any deprecated Docker SDK.
type Inspector interface {
	InspectLocalImage(ctx context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error)
}

// ExecFunc executes a container CLI binary and returns its stdout bytes.
type ExecFunc func(ctx context.Context, bin string, args ...string) ([]byte, error)

// CLIInspector implements Inspector by invoking `<bin> image inspect <rawRef>`.
type CLIInspector struct {
	bin  string
	exec ExecFunc
}

var _ Inspector = (*CLIInspector)(nil)

// NewCLIInspector constructs a CLIInspector defaulting bin to "docker" when blank
// and using os/exec with separate stdout/stderr capture when fn is nil.
func NewCLIInspector(bin string, fn ExecFunc) *CLIInspector {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = "docker"
	}
	if fn == nil {
		fn = func(ctx context.Context, b string, a ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, b, a...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				errMsg := oci.SanitizeLogValue(stderr.String(), 512)
				if errMsg != "" {
					return nil, fmt.Errorf("%w: %s", err, errMsg)
				}
				return nil, err
			}
			return out, nil
		}
	}
	return &CLIInspector{bin: bin, exec: fn}
}

type inspectPayload struct {
	ID           string           `json:"Id"`
	Digest       string           `json:"Digest"`
	RepoDigests  []string         `json:"RepoDigests"`
	OS           string           `json:"Os"`
	Architecture string           `json:"Architecture"`
	Variant      string           `json:"Variant"`
	Config       v1.Config        `json:"Config"`
	HealthCheck  *v1.HealthConfig `json:"HealthCheck"`
}

// InspectLocalImage runs `<bin> image inspect <rawRef>` and converts the output
// into a normalized diff.ImageSnapshot with Source set to "daemon".
func (i *CLIInspector) InspectLocalImage(ctx context.Context, rawRef string, target diff.PlatformSpec) (*diff.ImageSnapshot, error) {
	safeRef := oci.SanitizeLogValue(rawRef, 256)
	out, err := i.exec(ctx, i.bin, "image", "inspect", "--", rawRef)
	if err != nil {
		return nil, fmt.Errorf("%s image inspect %q failed: %w", i.bin, safeRef, err)
	}

	var items []inspectPayload
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("failed to parse %s inspect JSON for %q: %w", i.bin, safeRef, err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s image inspect %q returned empty result", i.bin, safeRef)
	}

	it := items[0]
	cfConfig := it.Config
	if cfConfig.Healthcheck == nil && it.HealthCheck != nil {
		cfConfig.Healthcheck = it.HealthCheck
	}

	cf := &v1.ConfigFile{
		OS:           it.OS,
		Architecture: it.Architecture,
		Variant:      it.Variant,
		Config:       cfConfig,
	}

	snap := oci.SnapshotFromConfigFile(rawRef, cf, target)
	snap.Source = "daemon"
	snap.ManifestDigest = normalizeDigestID(it.ID)
	snap.IndexDigest = extractIndexDigest(rawRef, it.RepoDigests, it.Digest)
	if it.OS != "" {
		snap.AvailablePlatforms = []diff.PlatformSpec{{
			OS:      it.OS,
			Arch:    it.Architecture,
			Variant: it.Variant,
		}}
	}
	return snap, nil
}

func normalizeDigestID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) == 64 && !strings.Contains(id, ":") && isHexString(id) {
		return "sha256:" + id
	}
	return id
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

func extractIndexDigest(rawRef string, repoDigests []string, fallbackDigest string) string {
	var targetRepo string
	if ref, err := name.ParseReference(rawRef); err == nil {
		targetRepo = ref.Context().Name()
	}

	firstDigest := ""
	for _, rd := range repoDigests {
		repoPart, dig, ok := strings.Cut(rd, "@")
		dig = strings.TrimSpace(dig)
		if !ok || dig == "" {
			continue
		}
		if firstDigest == "" {
			firstDigest = dig
		}
		if targetRepo != "" {
			if r, err := name.NewRepository(repoPart); err == nil && r.Name() == targetRepo {
				return dig
			}
		}
	}
	if firstDigest != "" {
		return firstDigest
	}
	return strings.TrimSpace(fallbackDigest)
}
