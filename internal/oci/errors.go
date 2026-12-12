package oci

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b[@-Z\\-_]`)

// SanitizeLogValue strips ANSI escape sequences, replaces control characters/newlines,
// and truncates overly long values so hostile image refs or stderr cannot inject terminal/log lines.
func SanitizeLogValue(s string, maxLen int) string {
	cleaned := ansiEscapeRe.ReplaceAllString(s, "")
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if maxLen > 0 && len(out) > maxLen {
		if maxLen > 3 {
			return out[:maxLen-3] + "..."
		}
		return out[:maxLen]
	}
	return out
}

// IsHeadUnsupported reports whether the registry rejected a HEAD manifest check
// with HTTP 405 (Method Not Allowed) or HTTP 501 (Not Implemented).
func IsHeadUnsupported(err error) bool {
	var tErr *transport.Error
	if errors.As(err, &tErr) {
		return tErr.StatusCode == http.StatusMethodNotAllowed || tErr.StatusCode == http.StatusNotImplemented
	}
	return false
}

// FormatRegistryError wraps registry transport errors with actionable exit-3 diagnostics.
func FormatRegistryError(rawRef string, ref name.Reference, err error) error {
	safeRef := SanitizeLogValue(rawRef, 256)
	trimmed := strings.TrimSpace(safeRef)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		suggested := strings.TrimPrefix(strings.TrimPrefix(trimmed, "http://"), "https://")
		return fmt.Errorf("invalid image reference %q: omit the http:// or https:// scheme (try %q)", safeRef, suggested)
	}
	var tErr *transport.Error
	if errors.As(err, &tErr) {
		reg := ""
		if ref != nil {
			reg = SanitizeLogValue(ref.Context().RegistryStr(), 128)
		}
		switch tErr.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("image or tag not found: %q (HTTP 404 MANIFEST_UNKNOWN)", safeRef)
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("authentication required for registry %s when fetching %q (HTTP %d): run `docker login %s` or configure CI credentials", reg, safeRef, tErr.StatusCode, reg)
		case http.StatusTooManyRequests:
			return fmt.Errorf("registry rate limit exceeded on %s for %q (HTTP 429): Docker Hub allows 100 anonymous pulls/6h vs 200 authenticated pulls/6h — run `docker login`", reg, safeRef)
		}
	}
	if err != nil {
		return fmt.Errorf("failed to fetch OCI metadata for %q: %s", safeRef, SanitizeLogValue(err.Error(), 512))
	}
	return fmt.Errorf("failed to fetch OCI metadata for %q", safeRef)
}
