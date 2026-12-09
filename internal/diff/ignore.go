package diff

import "strings"

var exactIgnoredEnv = map[string]bool{
	"PATH":            true,
	"GPG_KEYS":        true,
	"GPG_KEY":         true,
	"GOSU_VERSION":    true,
	"PG_MAJOR":        true,
	"PKG_RELEASE":     true,
	"NJS_RELEASE":     true,
	"DYNPKG_RELEASE":  true,
	"DEBIAN_FRONTEND": true,
	"LANG":            true,
	"TZ":              true,
}

func isIgnoredEnvKey(key string) bool {
	u := strings.ToUpper(strings.TrimSpace(key))
	if exactIgnoredEnv[u] {
		return true
	}
	if strings.HasPrefix(u, "LC_") || strings.HasPrefix(u, "BUILD_") {
		return true
	}
	if strings.HasSuffix(u, "_VERSION") || strings.HasSuffix(u, "_SHA256") ||
		strings.HasSuffix(u, "_SHA512") || strings.HasSuffix(u, "_DOWNLOAD_URL") {
		return true
	}
	return false
}
