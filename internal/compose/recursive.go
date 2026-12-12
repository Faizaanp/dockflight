package compose

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var skippedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	".terraform":   true,
}

// IsPathWithinRoot returns true if target (after resolving any existing symlinks)
// is equal to or contained within root.
func IsPathWithinRoot(root, target string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absRoot = normalizeHostPath(absRoot)

	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	absTarget = normalizeHostPath(absTarget)

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

// DiscoverRecursiveComposeFiles walks root and discovers at most one Compose file
// per directory, respecting defaultComposeNames priority
// ("compose.yaml" > "compose.yml" > "docker-compose.yml" > "docker-compose.yaml").
// Hidden directories (name starting with ".", except root itself) and
// skippedDirs (.git, node_modules, vendor, .terraform — matched case-insensitively)
// are pruned via filepath.SkipDir.
// File symlinks whose resolved targets escape root are skipped.
// Returned host paths are cleaned and sorted lexicographically.
func DiscoverRecursiveComposeFiles(root string) ([]string, error) {
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	cleanRoot := filepath.Clean(root)

	info, err := os.Stat(cleanRoot)
	if err != nil {
		return nil, fmt.Errorf("stat recursive root %q: %w", cleanRoot, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("recursive root %q is not a directory", cleanRoot)
	}

	byDir := make(map[string]string)
	bestIdx := make(map[string]int)

	err = filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == cleanRoot {
				return walkErr
			}
			// Skip unreadable subdirectories rather than aborting the entire recursive walk.
			return filepath.SkipDir
		}
		if d.IsDir() {
			if p != cleanRoot && (strings.HasPrefix(d.Name(), ".") || skippedDirs[strings.ToLower(d.Name())]) {
				return filepath.SkipDir
			}
			return nil
		}
		// Reject file symlinks that escape the recursive scan root.
		if d.Type()&fs.ModeSymlink != 0 {
			resolved, rErr := filepath.EvalSymlinks(p)
			if rErr != nil || !IsPathWithinRoot(cleanRoot, resolved) {
				return nil
			}
			if st, sErr := os.Stat(resolved); sErr != nil || st.IsDir() {
				return nil
			}
		}
		for i, cand := range defaultComposeNames {
			if d.Name() == cand {
				dir := filepath.Dir(p)
				if prev, exists := bestIdx[dir]; !exists || i < prev {
					bestIdx[dir] = i
					byDir[dir] = filepath.Clean(p)
				}
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(byDir) == 0 {
		return nil, nil
	}

	out := make([]string, 0, len(byDir))
	for _, f := range byDir {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}
