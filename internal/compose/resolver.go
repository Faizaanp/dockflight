package compose

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/faizaanp/dockflight/internal/diff"
)

type TargetPair struct {
	Service string
	OldRef  string
	NewRef  string
	Spec    *diff.ServiceSpec
}

func stripTagOrDigest(image string) string {
	base := image
	if idx := strings.Index(base, "@"); idx != -1 {
		base = base[:idx]
	}
	slashIdx := strings.LastIndex(base, "/")
	if colonIdx := strings.LastIndex(base, ":"); colonIdx > slashIdx {
		base = base[:colonIdx]
	}
	return base
}

func ResolveTargetFlagPairs(specs map[string]*diff.ServiceSpec, targets []string) ([]TargetPair, error) {
	var pairs []TargetPair
	seen := make(map[string]bool)
	for _, raw := range targets {
		svc, targetImg, ok := strings.Cut(raw, "=")
		svc = strings.TrimSpace(svc)
		targetImg = strings.TrimSpace(targetImg)
		if !ok || svc == "" || targetImg == "" {
			return nil, fmt.Errorf("invalid --target %q: expected <service>=<image[:tag]> or <service>=:<tag>", raw)
		}
		spec, exists := specs[svc]
		if !exists {
			return nil, fmt.Errorf("service %q in --target not found in Compose file (or has no `image:`)", svc)
		}
		if strings.HasPrefix(targetImg, ":") {
			targetImg = stripTagOrDigest(spec.Image) + targetImg
		}
		dedupKey := svc + "\x00" + targetImg
		if seen[dedupKey] {
			continue
		}
		seen[dedupKey] = true
		pairs = append(pairs, TargetPair{
			Service: svc,
			OldRef:  spec.Image,
			NewRef:  targetImg,
			Spec:    spec,
		})
	}
	return pairs, nil
}

func ResolveBaseFilePairs(ctx context.Context, baseOpts, newOpts LoadOptions) ([]TargetPair, string, error) {
	oldSpecs, _, err := LoadSpecs(ctx, baseOpts)
	if err != nil {
		return nil, "", err
	}
	newSpecs, displayPath, err := LoadSpecs(ctx, newOpts)
	if err != nil {
		return nil, "", err
	}
	return diffChangedSpecs(oldSpecs, newSpecs), displayPath, nil
}

func ResolveGitBasePairs(ctx context.Context, gitRef string, newOpts LoadOptions) ([]TargetPair, string, error) {
	resolvedNewFiles, err := discoverFiles(newOpts.WorkingDir, newOpts.Files)
	if err != nil {
		return nil, "", err
	}
	baseFiles, cleanup, err := ExportGitBaseFiles(ctx, gitRef, resolvedNewFiles, newOpts.WorkingDir)
	if err != nil {
		return nil, "", err
	}
	defer cleanup()

	newSpecs, displayPath, err := LoadSpecs(ctx, newOpts)
	if err != nil {
		return nil, "", err
	}
	if len(baseFiles) == 0 {
		return nil, displayPath, nil // Brand-new Compose file in branch
	}

	baseWD := newOpts.WorkingDir
	if baseWD == "" && len(resolvedNewFiles) > 0 {
		baseWD = filepath.Dir(resolvedNewFiles[0])
	}
	baseOpts := LoadOptions{
		Files:      baseFiles,
		EnvFile:    newOpts.EnvFile,
		WorkingDir: baseWD,
		Stderr:     newOpts.Stderr,
	}
	oldSpecs, _, err := LoadSpecs(ctx, baseOpts)
	if err != nil {
		return nil, "", err
	}
	return diffChangedSpecs(oldSpecs, newSpecs), displayPath, nil
}

func diffChangedSpecs(oldSpecs, newSpecs map[string]*diff.ServiceSpec) []TargetPair {
	var names []string
	for name := range newSpecs {
		names = append(names, name)
	}
	sort.Strings(names)
	var pairs []TargetPair
	for _, name := range names {
		oldSvc, existed := oldSpecs[name]
		if !existed {
			continue // Newly added service — skip cleanly per v2.3 spec
		}
		newSvc := newSpecs[name]
		if oldSvc.Image == newSvc.Image {
			continue
		}
		pairs = append(pairs, TargetPair{
			Service: name,
			OldRef:  oldSvc.Image,
			NewRef:  newSvc.Image,
			Spec:    newSvc, // CRITICAL: evaluate against NEW Compose spec!
		})
	}
	return pairs
}
