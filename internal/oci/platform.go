package oci

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

// DefaultPlatform always targets Linux containers, never host OS (windows/darwin).
func DefaultPlatform() diff.PlatformSpec {
	arch := runtime.GOARCH
	variant := ""
	if arch == "arm64" {
		variant = "v8"
	}
	return diff.PlatformSpec{OS: "linux", Arch: arch, Variant: variant}
}

// ParsePlatform parses "<os>/<arch>[/<variant>]" into a normalized PlatformSpec.
func ParsePlatform(s string) (diff.PlatformSpec, error) {
	parts := strings.Split(strings.TrimSpace(s), "/")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" {
		return diff.PlatformSpec{}, fmt.Errorf("invalid --platform %q: expected <os>/<arch>[/<variant>]", s)
	}
	if len(parts) == 3 && parts[2] == "" {
		return diff.PlatformSpec{}, fmt.Errorf("invalid --platform %q: expected <os>/<arch>[/<variant>]", s)
	}
	p := diff.PlatformSpec{OS: parts[0], Arch: parts[1]}
	if len(parts) == 3 {
		p.Variant = parts[2]
	} else if p.Arch == "arm64" {
		p.Variant = "v8"
	}
	return p, nil
}

// FormatPlatform formats a PlatformSpec for display and deduplication keys.
func FormatPlatform(p diff.PlatformSpec) string {
	if p.Variant != "" && !(p.Arch == "arm64" && p.Variant == "v8") {
		return fmt.Sprintf("%s/%s/%s", p.OS, p.Arch, p.Variant)
	}
	return fmt.Sprintf("%s/%s", p.OS, p.Arch)
}
