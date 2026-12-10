package diff

import "strings"

var exactIgnoredEnv = map[string]bool{
	"PATH":                true,
	"GPG_KEYS":            true,
	"GPG_KEY":             true,
	"GOSU_VERSION":        true,
	"PG_MAJOR":            true,
	"PKG_RELEASE":         true,
	"NJS_RELEASE":         true,
	"DYNPKG_RELEASE":      true,
	"DEBIAN_FRONTEND":     true,
	"LANG":                true,
	"TZ":                  true,
	"DOCKER_PG_LLVM_DEPS": true,
	"BUILDTIME":           true,
	"VCS_REF":             true,
	"GIT_COMMIT":          true,
	"COMMIT_SHA":          true,
}

func isIgnoredEnvKey(key string) bool {
	u := strings.ToUpper(strings.TrimSpace(key))
	if exactIgnoredEnv[u] {
		return true
	}
	if strings.HasPrefix(u, "LC_") || strings.HasPrefix(u, "BUILD_") || strings.HasPrefix(u, "SOURCE_") {
		return true
	}
	for _, suf := range []string{
		"_VERSION",
		"_MAJOR",
		"_SHA256",
		"_SHA512",
		"_DOWNLOAD_URL",
		"_DOWNLOAD_SHA",
		"_DOWNLOAD_SHA1",
		"_GPG_KEYS",
		"_GPG_KEY",
		"_LLVM_DEPS",
		"_BUILD",
		"_BUILD_URL",
		"_BUILD_IMAGE",
		"_BUILD_IMAGE_URL",
		"_SOURCE_REF",
		"_SOURCE_COMMIT",
		"_SOURCE_URL",
		"_REPOSITORY_URL",
		"_COMMIT_SHA",
		"_GIT_COMMIT",
		"_GIT_SHA",
	} {
		if strings.HasSuffix(u, suf) {
			return true
		}
	}
	return false
}
