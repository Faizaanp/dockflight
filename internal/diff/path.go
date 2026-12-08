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
		return true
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
	if strings.Contains(val, "://") {
		return false
	}
	u := strings.ToUpper(key)
	if u == "PGDATA" || u == "DATA_DIR" ||
		strings.HasSuffix(u, "_DATA") || strings.HasSuffix(u, "_DATA_DIR") ||
		strings.HasSuffix(u, "_DIR") || strings.HasSuffix(u, "_PATH") || strings.HasSuffix(u, "_HOME") {
		return true
	}
	return strings.HasPrefix(val, "/")
}

var relativeFileExts = []string{
	".jar", ".py", ".js", ".mjs", ".cjs", ".sh",
	".yml", ".yaml", ".json", ".toml", ".conf", ".cfg", ".ini", ".env", ".sql",
}

func commandHasRelativePath(args []string) bool {
	for _, a := range args {
		tok := strings.TrimSpace(a)
		if tok == "" || strings.Contains(tok, "://") {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if _, val, ok := strings.Cut(tok, "="); ok {
				tok = strings.TrimSpace(val)
			} else {
				continue
			}
		}
		if tok == "" || strings.HasPrefix(tok, "/") || strings.Contains(tok, "://") {
			continue
		}
		if strings.HasPrefix(tok, "./") || strings.HasPrefix(tok, "../") || strings.Contains(tok, "/") {
			return true
		}
		if !strings.Contains(tok, ":") {
			lower := strings.ToLower(tok)
			for _, ext := range relativeFileExts {
				if strings.HasSuffix(lower, ext) && len(lower) > len(ext) {
					return true
				}
			}
		}
	}
	return false
}

func commandReferencesPath(args []string, p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	cleanP := path.Clean(p)
	for _, a := range args {
		for _, field := range strings.Fields(a) {
			tok := strings.Trim(field, "\"'`;")
			if tok == "" {
				continue
			}
			candidates := []string{tok}
			if _, val, ok := strings.Cut(tok, "="); ok {
				val = strings.Trim(val, "\"'`;")
				if val != "" {
					candidates = append(candidates, val)
				}
			}
			for _, c := range candidates {
				if c == "" {
					continue
				}
				cleanC := path.Clean(c)
				if cleanC == cleanP {
					return true
				}
				if cleanP != "/" && strings.HasPrefix(cleanC, cleanP+"/") {
					return true
				}
			}
		}
	}
	return false
}
