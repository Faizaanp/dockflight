package diff

import "strings"

var exactIgnoredEnv = map[string]bool{
	"PATH":                true,
	"GPG_KEYS":            true,
	"GPG_KEY":             true,
	"GOSU_VERSION":        true,
	"PG_MAJOR":            true,
	"MYSQL_MAJOR":         true,
	"MARIADB_MAJOR":       true,
	"MONGO_MAJOR":         true,
	"PKG_RELEASE":         true,
	"NJS_RELEASE":         true,
	"DYNPKG_RELEASE":      true,
	"DEBIAN_FRONTEND":     true,
	"LANG":                true,
	"TZ":                  true,
	"DOCKER_PG_LLVM_DEPS": true,
	"PHP_URL":             true,
	"PHP_ASC_URL":         true,
	"PHP_SHA256":          true,
	"PHP_CFLAGS":          true,
	"PHP_CPPFLAGS":        true,
	"PHP_LDFLAGS":         true,
	"PYTHON_GET_PIP_URL":  true,
	"BUILDTIME":           true,
	"VCS_REF":             true,
	"GIT_COMMIT":          true,
	"COMMIT_SHA":          true,
	"SOURCE_DATE_EPOCH":   true,
	"SOURCE_COMMIT":       true,
	"SOURCE_REF":          true,
	"SOURCE_BRANCH":       true,
	"SOURCE_TAG":          true,
	"SOURCE_REV":          true,
	"SOURCE_URL":          true,
	"SOURCE_REPO":         true,
	"SOURCE_REPOSITORY":   true,
}

func isIgnoredEnvKey(key string) bool {
	u := strings.ToUpper(strings.TrimSpace(key))
	if exactIgnoredEnv[u] {
		return true
	}
	if strings.HasPrefix(u, "LC_") || strings.HasPrefix(u, "BUILD_") {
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
		"_ASC_URL",
		"_GET_PIP_URL",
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
