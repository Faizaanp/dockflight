package diff

import (
	"path"
	"strings"
)

func isWithinMount(containerPath, mountTarget string) bool {
	if containerPath == "" || mountTarget == "" {
		return false
	}
	cleanPath := path.Clean(containerPath)
	cleanMount := path.Clean(mountTarget)
	if cleanMount == "/" {
		return strings.HasPrefix(cleanPath, "/")
	}
	return cleanPath == cleanMount || strings.HasPrefix(cleanPath, cleanMount+"/")
}

func matchingMount(containerPath string, mounts []MountSpec) (MountSpec, bool) {
	for _, m := range mounts {
		if isWithinMount(containerPath, m.Target) {
			return m, true
		}
	}
	return MountSpec{}, false
}

func isPathLikeEnv(key, val string) bool {
	u := strings.ToUpper(key)
	if u == "PGDATA" || strings.Contains(u, "DATA") ||
		strings.HasSuffix(u, "_DIR") || strings.HasSuffix(u, "_PATH") || strings.HasSuffix(u, "_HOME") {
		return true
	}
	return strings.HasPrefix(val, "/")
}

func commandHasRelativePath(args []string) bool {
	for _, a := range args {
		tok := strings.TrimSpace(a)
		if tok == "" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "/") || strings.Contains(tok, "://") {
			continue
		}
		if strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") || strings.Contains(tok, "/") {
			return true
		}
	}
	return false
}
