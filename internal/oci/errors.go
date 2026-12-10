package oci

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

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
	trimmed := strings.TrimSpace(rawRef)
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		suggested := strings.TrimPrefix(strings.TrimPrefix(trimmed, "http://"), "https://")
		return fmt.Errorf("invalid image reference %q: omit the http:// or https:// scheme (try %q)", rawRef, suggested)
	}
	var tErr *transport.Error
	if errors.As(err, &tErr) {
		reg := ""
		if ref != nil {
			reg = ref.Context().RegistryStr()
		}
		switch tErr.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("image or tag not found: %q (HTTP 404 MANIFEST_UNKNOWN)", rawRef)
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("authentication required for registry %s when fetching %q (HTTP %d): run `docker login %s` or configure CI credentials", reg, rawRef, tErr.StatusCode, reg)
		case http.StatusTooManyRequests:
			return fmt.Errorf("registry rate limit exceeded on %s for %q (HTTP 429): Docker Hub allows 100 anonymous pulls/6h vs 200 authenticated pulls/6h — run `docker login`", reg, rawRef)
		}
	}
	return fmt.Errorf("failed to fetch OCI metadata for %q: %w", rawRef, err)
}
