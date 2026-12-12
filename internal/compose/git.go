package compose

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func normalizeHostPath(p string) string {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(p)))
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = resolved
	}
	if vol := filepath.VolumeName(cleaned); len(vol) == 2 && vol[1] == ':' {
		cleaned = strings.ToUpper(vol) + cleaned[len(vol):]
	}
	return cleaned
}

// ExportGitBaseFiles writes <gitRef>:<repo-rel-posix-path> to temp files; returns empty slice (no error) if all files are brand-new in branch.
func ExportGitBaseFiles(ctx context.Context, gitRef string, files []string, wd string) ([]string, func(), error) {
	resolvedFiles, err := discoverFiles(wd, files)
	if err != nil {
		return nil, func() {}, err
	}
	topCmd := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	if wd != "" {
		topCmd.Dir = wd
	} else if len(resolvedFiles) > 0 {
		if abs0, absErr := filepath.Abs(resolvedFiles[0]); absErr == nil {
			topCmd.Dir = filepath.Dir(abs0)
		}
	}
	topOut, err := topCmd.CombinedOutput()
	if err != nil {
		return nil, func() {}, fmt.Errorf("git rev-parse --show-toplevel failed: %s", strings.TrimSpace(string(topOut)))
	}
	repoRoot := normalizeHostPath(string(topOut))

	// Verify gitRef exists locally (catch shallow CI clones with exact remediation).
	if strings.Trim(gitRef, "0") == "" && gitRef != "" {
		return nil, func() {}, fmt.Errorf("git base ref %q is an all-zero SHA (no previous commit to compare against)", gitRef)
	}
	verifyCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "rev-parse", "--verify", gitRef+"^{commit}")
	if vOut, vErr := verifyCmd.CombinedOutput(); vErr != nil {
		fetchRemote := "origin"
		fetchRef := gitRef
		if !strings.HasPrefix(gitRef, "refs/") {
			if rem, br, ok := strings.Cut(gitRef, "/"); ok && rem != "" && br != "" {
				if rem == "origin" || rem == "upstream" {
					fetchRemote = rem
					fetchRef = br
				} else {
					checkRem := exec.CommandContext(ctx, "git", "-C", repoRoot, "remote", "get-url", rem)
					if checkRem.Run() == nil {
						fetchRemote = rem
						fetchRef = br
					}
				}
			}
		}
		return nil, func() {}, fmt.Errorf(
			"git base ref %q is not present locally (%s): in shallow CI clones, run `git fetch %s %s --depth=1` or set `fetch-depth: 0` in actions/checkout",
			gitRef, strings.TrimSpace(string(vOut)), fetchRemote, fetchRef,
		)
	}

	tmpDir, err := os.MkdirTemp("", "dockflight-gitbase-*")
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	var exported []string
	for i, f := range resolvedFiles {
		absF, err := filepath.Abs(f)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		normAbsF := normalizeHostPath(absF)
		rel, err := filepath.Rel(repoRoot, normAbsF)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			cleanup()
			return nil, func() {}, fmt.Errorf("compose file '%s' is outside git repository root '%s'", normAbsF, repoRoot)
		}
		posixRel := filepath.ToSlash(rel)
		var stdout, stderr bytes.Buffer
		showCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "show", gitRef+":"+posixRel)
		showCmd.Stdout = &stdout
		showCmd.Stderr = &stderr
		if err := showCmd.Run(); err != nil {
			errMsg := stderr.String()
			if strings.Contains(errMsg, "does not exist in") || strings.Contains(errMsg, "exists on disk, but not in") {
				continue // Brand-new Compose file in this PR/branch — skip cleanly!
			}
			cleanup()
			return nil, func() {}, fmt.Errorf("git show %s:%s failed: %s", gitRef, posixRel, strings.TrimSpace(errMsg))
		}
		dst := filepath.Join(tmpDir, fmt.Sprintf("%d-%s", i, filepath.Base(f)))
		if err := os.WriteFile(dst, stdout.Bytes(), 0o644); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		exported = append(exported, dst)
	}
	return exported, cleanup, nil
}

// ReadGitBaseFile reads a single file (e.g., .dockflight.yml) at gitRef from the git repository.
// Returns (nil, false, nil) if the file does not exist at gitRef or is outside the repo.
func ReadGitBaseFile(ctx context.Context, gitRef, filePath, wd string) ([]byte, bool, error) {
	if strings.TrimSpace(gitRef) == "" || strings.TrimSpace(filePath) == "" {
		return nil, false, nil
	}
	absF, err := filepath.Abs(filePath)
	if err != nil {
		return nil, false, err
	}
	topCmd := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	if wd != "" {
		topCmd.Dir = wd
	} else {
		topCmd.Dir = filepath.Dir(absF)
	}
	topOut, err := topCmd.CombinedOutput()
	if err != nil {
		return nil, false, fmt.Errorf("git rev-parse --show-toplevel failed: %s", strings.TrimSpace(string(topOut)))
	}
	repoRoot := normalizeHostPath(string(topOut))
	normAbsF := normalizeHostPath(absF)
	rel, err := filepath.Rel(repoRoot, normAbsF)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false, nil
	}
	posixRel := filepath.ToSlash(rel)
	var stdout, stderr bytes.Buffer
	showCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "show", gitRef+":"+posixRel)
	showCmd.Stdout = &stdout
	showCmd.Stderr = &stderr
	if err := showCmd.Run(); err != nil {
		errMsg := stderr.String()
		if strings.Contains(errMsg, "does not exist in") || strings.Contains(errMsg, "exists on disk, but not in") || strings.Contains(errMsg, "Path ") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("git show %s:%s failed: %s", gitRef, posixRel, strings.TrimSpace(errMsg))
	}
	return stdout.Bytes(), true, nil
}
