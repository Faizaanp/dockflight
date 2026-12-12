package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/faizaanp/dockflight/internal/compose"
	"github.com/faizaanp/dockflight/internal/config"
	"github.com/faizaanp/dockflight/internal/daemon"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/kb"
	"github.com/faizaanp/dockflight/internal/lock"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/output"
	"github.com/faizaanp/dockflight/internal/releases"
	"github.com/spf13/cobra"
)

var newReleaseScanner = func() *releases.Scanner {
	return releases.NewScanner(releases.ScannerOptions{})
}

var newDaemonInspector = func(bin string) daemon.Inspector {
	return daemon.NewCLIInspector(bin, nil)
}

func newCheckCmd(gf *GlobalFlags, stdout, stderr io.Writer) *cobra.Command {
	var files []string
	var targets []string
	var baseFile string
	var gitBase string
	var envFile string
	var lockfilePath string
	var latest bool
	var useDaemon bool
	var daemonBin string
	var recursiveDir string
	var allowIgnoreCritical bool

	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check OCI image contract updates against your Compose configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			modes := 0
			if len(targets) > 0 {
				modes++
			}
			if baseFile != "" {
				modes++
			}
			if gitBase != "" {
				modes++
			}
			if latest {
				modes++
			}
			if modes > 1 {
				return errors.New("--target, --base-file, --git-base, and --latest are mutually exclusive")
			}

			lockfileSet := cmd.Flags().Changed("lockfile")
			if lockfileSet && (modes > 0 || useDaemon) {
				return errors.New("--lockfile cannot be combined with --target, --base-file, --git-base, --latest, or --daemon")
			}
			if lockfileSet && strings.TrimSpace(lockfilePath) == "" {
				return errors.New("--lockfile cannot be empty")
			}
			if useDaemon && (baseFile != "" || gitBase != "") {
				return errors.New("--daemon cannot be combined with --base-file or --git-base")
			}

			recursiveSet := cmd.Flags().Changed("recursive")
			if recursiveSet && strings.TrimSpace(recursiveDir) == "" {
				return errors.New("--recursive cannot be empty")
			}
			if recursiveSet && (len(files) > 0 || len(targets) > 0 || baseFile != "" || lockfileSet) {
				return errors.New("--recursive cannot be combined with -f/--file, --target, --base-file, or --lockfile")
			}

			if err := output.ValidateFormat(gf.Format); err != nil {
				return err
			}
			if gf.Timeout < 0 {
				return fmt.Errorf("invalid --timeout %s: must be >= 0", gf.Timeout)
			}

			plat := oci.DefaultPlatform()
			if gf.Platform != "" {
				var err error
				plat, err = oci.ParsePlatform(gf.Platform)
				if err != nil {
					return err
				}
			}

			kbEngine, err := kb.LoadEmbedded()
			if err != nil {
				return err
			}

			ctx := cmd.Context()
			if gf.Timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, gf.Timeout)
				defer cancel()
			}

			var pairs []compose.TargetPair
			var displayPath string
			var client *oci.Client
			var ignoreCfg config.IgnoreFile
			var hasRootIgnore bool
			var rootIgnore config.IgnoreFile
			var stackIgnores map[string]config.IgnoreFile
			var stackErrors []string

			if recursiveSet {
				stackFiles, err := compose.DiscoverRecursiveComposeFiles(recursiveDir)
				if err != nil {
					return err
				}
				if len(stackFiles) == 0 {
					return fmt.Errorf("no Compose files found under %q", recursiveDir)
				}

				cleanRoot := filepath.Clean(recursiveDir)
				absRoot, absErr := filepath.Abs(cleanRoot)
				if absErr != nil {
					absRoot = cleanRoot
				}
				rootIgnorePath := filepath.Join(cleanRoot, config.DefaultIgnoreFileName)
				rootIgnore, hasRootIgnore, err = loadIgnoreForMode(ctx, gitBase, rootIgnorePath, cleanRoot)
				if err != nil {
					return err
				}

				client, err = oci.NewClient(oci.ClientOptions{
					Platform:  plat,
					NoCache:   gf.NoCache,
					UserAgent: "dockflight/" + Version,
				})
				if err != nil {
					return err
				}

				stackIgnores = make(map[string]config.IgnoreFile)
				lockedStacks := 0
				skippedUnlocked := 0

				for _, cf := range stackFiles {
					absCF, absCFErr := filepath.Abs(cf)
					if absCFErr != nil {
						absCF = cf
					}
					rel, relErr := filepath.Rel(absRoot, absCF)
					if relErr != nil {
						rel = cf
					}
					relCompose := filepath.ToSlash(rel)
					stackDir := filepath.Dir(cf)
					absStackDir, absStackErr := filepath.Abs(stackDir)
					if absStackErr != nil {
						absStackDir = stackDir
					}

					stackLabel := path.Dir(relCompose)
					if stackLabel == "." {
						stackLabel = relCompose
					}

					if absStackDir != absRoot {
						stackIgnorePath := filepath.Join(stackDir, config.DefaultIgnoreFileName)
						stackIgnore, hasStackIgnore, igErr := loadIgnoreForMode(ctx, gitBase, stackIgnorePath, stackDir)
						if igErr != nil {
							stackErrors = append(stackErrors, fmt.Sprintf("stack %s: %v", relCompose, igErr))
							fmt.Fprintf(stderr, "warning: stack %s: %v\n", relCompose, igErr)
							continue
						}
						if hasStackIgnore {
							stackIgnores[relCompose] = stackIgnore
						}
					}

					stackOpts := compose.LoadOptions{
						Files:       []string{cf},
						EnvFile:     envFile,
						WorkingDir:  stackDir,
						ContainRoot: absRoot,
						Stderr:      stderr,
					}

					var stackPairs []compose.TargetPair
					var stackErr error
					switch {
					case gitBase != "":
						stackPairs, _, stackErr = compose.ResolveGitBasePairs(ctx, gitBase, stackOpts)
					case latest:
						var specs map[string]*diff.ServiceSpec
						specs, _, stackErr = compose.LoadSpecs(ctx, stackOpts)
						if stackErr == nil {
							stackPairs, stackErr = discoverLatestPairs(ctx, client, specs, gf.Concurrency, stackLabel, stderr)
						}
					case useDaemon:
						var specs map[string]*diff.ServiceSpec
						specs, _, stackErr = compose.LoadSpecs(ctx, stackOpts)
						if stackErr == nil {
							stackPairs = buildBareDaemonPairs(specs)
						}
					default:
						stackLockPath := filepath.Join(stackDir, lock.DefaultFileName)
						lf, lErr := lock.Read(stackLockPath)
						if errors.Is(lErr, os.ErrNotExist) {
							skippedUnlocked++
							fmt.Fprintf(stderr, "note: stack %s: no dockflight.lock found; skipping\n", stackLabel)
							continue
						}
						if lErr != nil {
							stackErr = lErr
							break
						}
						lockedStacks++
						var specs map[string]*diff.ServiceSpec
						specs, _, stackErr = compose.LoadSpecs(ctx, stackOpts)
						if stackErr == nil {
							stackPairs, stackErr = buildPairsFromLockfile(lf, stackLockPath, specs, plat, stderr)
						}
					}
					if stackErr != nil {
						if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
							return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, stackErr)
						}
						stackErrors = append(stackErrors, fmt.Sprintf("stack %s: %v", relCompose, stackErr))
						fmt.Fprintf(stderr, "warning: stack %s: %v\n", relCompose, stackErr)
						continue
					}
					if err := ctx.Err(); err != nil {
						if gf.Timeout > 0 && errors.Is(err, context.DeadlineExceeded) {
							return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
						}
						return err
					}

					stackRelDir := path.Dir(relCompose)
					for j := range stackPairs {
						if stackPairs[j].Spec != nil {
							stackPairs[j].Spec.ComposeFile = relCompose
						}
						if stackRelDir != "." {
							stackPairs[j].Service = stackRelDir + "/" + stackPairs[j].Service
							if stackPairs[j].Spec != nil {
								stackPairs[j].Spec.Name = stackPairs[j].Service
							}
						}
					}
					pairs = append(pairs, stackPairs...)
				}

				if skippedUnlocked > 0 {
					fmt.Fprintf(stderr, "note: %d of %d discovered stack(s) skipped (no dockflight.lock)\n", skippedUnlocked, len(stackFiles))
				}
				if !latest && !useDaemon && gitBase == "" && lockedStacks == 0 && len(stackErrors) == 0 {
					return errors.New("no dockflight.lock found in any discovered stack; run 'dockflight lock', pass --daemon, or specify --git-base or --latest")
				}
				displayPath = filepath.ToSlash(cleanRoot)
			} else {
				loadOpts := compose.LoadOptions{Files: files, EnvFile: envFile, Stderr: stderr}
				switch {
				case len(targets) > 0:
					var specs map[string]*diff.ServiceSpec
					specs, displayPath, err = compose.LoadSpecs(ctx, loadOpts)
					if err == nil {
						pairs, err = compose.ResolveTargetFlagPairs(specs, targets)
					}
				case baseFile != "":
					baseOpts := compose.LoadOptions{Files: []string{baseFile}, EnvFile: envFile, Stderr: stderr}
					pairs, displayPath, err = compose.ResolveBaseFilePairs(ctx, baseOpts, loadOpts)
				case gitBase != "":
					pairs, displayPath, err = compose.ResolveGitBasePairs(ctx, gitBase, loadOpts)
				case latest:
					var specs map[string]*diff.ServiceSpec
					specs, displayPath, err = compose.LoadSpecs(ctx, loadOpts)
					if err == nil {
						client, err = oci.NewClient(oci.ClientOptions{
							Platform:  plat,
							NoCache:   gf.NoCache,
							UserAgent: "dockflight/" + Version,
						})
						if err == nil {
							pairs, err = discoverLatestPairs(ctx, client, specs, gf.Concurrency, "", stderr)
							if err != nil && gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
								err = fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
							}
						}
					}
				case useDaemon:
					var specs map[string]*diff.ServiceSpec
					specs, displayPath, err = compose.LoadSpecs(ctx, loadOpts)
					if err == nil {
						pairs = buildBareDaemonPairs(specs)
					}
				default:
					var specs map[string]*diff.ServiceSpec
					specs, displayPath, err = compose.LoadSpecs(ctx, loadOpts)
					if err == nil {
						pairs, err = resolveLockfilePairs(files, lockfilePath, lockfileSet, specs, plat, stderr)
					}
				}
				if err != nil {
					if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
						return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
					}
					return err
				}
				if err := ctx.Err(); err != nil {
					if gf.Timeout > 0 && errors.Is(err, context.DeadlineExceeded) {
						return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
					}
					return err
				}

				composeDir := "."
				if resolvedFiles, rErr := compose.DiscoverFiles("", files); rErr == nil && len(resolvedFiles) > 0 {
					composeDir = filepath.Dir(resolvedFiles[0])
				}
				ignoreCfg, _, err = discoverIgnoreForMode(ctx, gitBase, composeDir, ".")
				if err != nil {
					return err
				}
			}

			if client == nil {
				client, err = oci.NewClient(oci.ClientOptions{
					Platform:  plat,
					NoCache:   gf.NoCache,
					UserAgent: "dockflight/" + Version,
				})
				if err != nil {
					return err
				}
			}

			var inspector daemon.Inspector
			if useDaemon {
				inspector = newDaemonInspector(daemonBin)
			}

			var scanner *releases.Scanner
			if !gf.NoReleases {
				scanner = newReleaseScanner()
			}

			svcReports, err := evaluatePairsConcurrently(ctx, client, inspector, kbEngine, scanner, pairs, plat, gf.Concurrency)
			if err != nil {
				if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
				}
				return err
			}

			applyOpts := config.ApplyOptions{
				AllowCritical: allowIgnoreCritical,
				Ctx:           ctx,
			}
			var suppressed []diff.SuppressedFinding
			var suppressWarnings []string
			if recursiveSet {
				for i := range svcReports {
					if i < len(pairs) && pairs[i].Spec != nil {
						svcReports[i].ComposeFile = pairs[i].Spec.ComposeFile
					}
					if stackIg, ok := stackIgnores[svcReports[i].ComposeFile]; ok {
						filtered, s, w := stackIg.ApplySuppressionsWithOptions(svcReports[i:i+1], applyOpts)
						svcReports[i] = filtered[0]
						suppressed = append(suppressed, s...)
						suppressWarnings = append(suppressWarnings, w...)
					}
				}
				if hasRootIgnore {
					var s []diff.SuppressedFinding
					var w []string
					svcReports, s, w = rootIgnore.ApplySuppressionsWithOptions(svcReports, applyOpts)
					suppressed = append(suppressed, s...)
					suppressWarnings = append(suppressWarnings, w...)
				}
			} else if len(ignoreCfg.Ignore) > 0 {
				var s []diff.SuppressedFinding
				var w []string
				svcReports, s, w = ignoreCfg.ApplySuppressionsWithOptions(svcReports, applyOpts)
				suppressed = append(suppressed, s...)
				suppressWarnings = append(suppressWarnings, w...)
			}
			for _, w := range suppressWarnings {
				fmt.Fprintf(stderr, "warning: %s\n", w)
			}

			code := diff.ComputeExitCode(svcReports, gf.Strict)
			footer := diff.MandatoryFooter
			if len(suppressed) > 0 {
				footer = fmt.Sprintf("%s\n(%d finding(s) suppressed via .dockflight.yml: %s)", diff.MandatoryFooter, len(suppressed), formatSuppressedSummary(suppressed))
			}
			rep := diff.Report{
				Mode:        "check",
				ComposePath: displayPath,
				Platform:    oci.FormatPlatform(plat),
				Services:    svcReports,
				Suppressed:  suppressed,
				Footer:      footer,
				ExitCode:    code,
			}
			if err := output.Render(stdout, gf.Format, rep, isTTY(stdout)); err != nil {
				return err
			}
			if len(stackErrors) > 0 {
				return &codedError{code: 3, err: fmt.Errorf("%d stack(s) failed during recursive scan: %s", len(stackErrors), strings.Join(stackErrors, "; "))}
			}
			if code != 0 {
				return &codedError{code: code}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVarP(&files, "file", "f", nil, "Compose file path(s)")
	cmd.Flags().StringArrayVar(&targets, "target", nil, "Target service update: svc=image[:tag] or svc=:tag (repeatable)")
	cmd.Flags().StringVar(&baseFile, "base-file", "", "Compare against a previous Compose file")
	cmd.Flags().StringVar(&gitBase, "git-base", "", "Compare against Compose file at a git ref (e.g. origin/main)")
	cmd.Flags().StringVar(&envFile, "env-file", "", "Alternate project .env file for interpolation (default .env)")
	cmd.Flags().StringVar(&lockfilePath, "lockfile", "", "Path to dockflight.lock (default <compose-dir>/dockflight.lock)")
	cmd.Flags().BoolVar(&latest, "latest", false, "Check Compose services against newest flavor-compatible semver tag in registry")
	cmd.Flags().BoolVar(&useDaemon, "daemon", false, "Inspect current local image(s) from Docker/Podman daemon")
	cmd.Flags().StringVar(&daemonBin, "daemon-bin", "docker", "Container CLI binary for --daemon (e.g. docker, podman)")
	cmd.Flags().StringVar(&recursiveDir, "recursive", "", "Recursively scan directory for Compose stacks")
	cmd.Flags().BoolVar(&allowIgnoreCritical, "allow-ignore-critical", false, "Allow .dockflight.yml to suppress CRITICAL findings")
	return cmd
}

func sortedServiceNames(specs map[string]*diff.ServiceSpec) []string {
	names := make([]string, 0, len(specs))
	for name := range specs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func stripDigest(rawRef string) string {
	s := strings.TrimSpace(rawRef)
	if at := strings.IndexByte(s, '@'); at != -1 {
		return s[:at]
	}
	return s
}

func buildBareDaemonPairs(specs map[string]*diff.ServiceSpec) []compose.TargetPair {
	names := sortedServiceNames(specs)
	pairs := make([]compose.TargetPair, 0, len(names))
	for _, svcName := range names {
		spec := specs[svcName]
		pairs = append(pairs, compose.TargetPair{
			Service: svcName,
			OldRef:  spec.Image,
			NewRef:  spec.Image,
			Spec:    spec,
		})
	}
	return pairs
}

func resolveLockfilePairs(files []string, lockfilePath string, lockfileSet bool, specs map[string]*diff.ServiceSpec, plat diff.PlatformSpec, stderr io.Writer) ([]compose.TargetPair, error) {
	resolvedLockPath, err := resolveLockfilePath(files, lockfilePath, lockfileSet)
	if err != nil {
		return nil, err
	}

	lf, err := lock.Read(resolvedLockPath)
	if err != nil {
		if !lockfileSet && errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("no dockflight.lock found; run 'dockflight lock', pass --daemon, or specify --target, --base-file, --git-base, or --latest")
		}
		return nil, err
	}

	return buildPairsFromLockfile(lf, resolvedLockPath, specs, plat, stderr)
}

func buildPairsFromLockfile(lf lock.File, lockPath string, specs map[string]*diff.ServiceSpec, plat diff.PlatformSpec, stderr io.Writer) ([]compose.TargetPair, error) {
	targetPlat := oci.FormatPlatform(plat)
	if lf.Platform != "" && lf.Platform != targetPlat {
		return nil, fmt.Errorf("lockfile platform %q does not match target platform %q; re-run 'dockflight lock --platform %s'", lf.Platform, targetPlat, targetPlat)
	}

	names := sortedServiceNames(specs)
	var pairs []compose.TargetPair
	for _, svcName := range names {
		spec := specs[svcName]
		locked, ok := lf.Services[svcName]
		if !ok {
			fmt.Fprintf(stderr, "note: service %s not in %s; skipping (run 'dockflight lock' to pin)\n", svcName, lockPath)
			continue
		}
		img := strings.TrimSpace(locked.Image)
		dig := strings.TrimSpace(locked.IndexDigest)
		if img == "" || dig == "" {
			return nil, fmt.Errorf("lockfile service %s has empty image or index_digest", svcName)
		}
		oldRef := stripDigest(img) + "@" + dig
		pairs = append(pairs, compose.TargetPair{
			Service: svcName,
			OldRef:  oldRef,
			NewRef:  spec.Image,
			Spec:    spec,
		})
	}
	return pairs, nil
}

func discoverLatestPairs(ctx context.Context, client *oci.Client, specs map[string]*diff.ServiceSpec, concurrency int, stackPrefix string, stderr io.Writer) ([]compose.TargetPair, error) {
	if concurrency < 1 {
		concurrency = 1
	}

	names := sortedServiceNames(specs)
	type discoveryResult struct {
		newRef string
		found  bool
	}
	results := make([]discoveryResult, len(names))

	discCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for i, svcName := range names {
		spec := specs[svcName]
		wg.Add(1)
		go func(idx int, name string, sp *diff.ServiceSpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-discCtx.Done():
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", name, discCtx.Err())
					cancel()
				})
				return
			}
			defer func() { <-sem }()

			newRef, found, err := client.DiscoverLatestTag(discCtx, sp.Image)
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", name, err)
					cancel()
				})
				return
			}
			results[idx] = discoveryResult{newRef: newRef, found: found}
		}(i, svcName, spec)
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var pairs []compose.TargetPair
	for i, svcName := range names {
		spec := specs[svcName]
		res := results[i]
		if !res.found {
			label := svcName
			if stackPrefix != "" {
				label = stackPrefix + "/" + svcName
			}
			fmt.Fprintf(stderr, "note: service %s (%s): no newer flavor-compatible semver tag (already newest or non-semver tag); skipping\n", label, spec.Image)
			continue
		}
		pairs = append(pairs, compose.TargetPair{
			Service: svcName,
			OldRef:  spec.Image,
			NewRef:  res.newRef,
			Spec:    spec,
		})
	}
	return pairs, nil
}

func evaluatePairsConcurrently(ctx context.Context, client *oci.Client, inspector daemon.Inspector, kbEngine *kb.Engine, scanner *releases.Scanner, pairs []compose.TargetPair, plat diff.PlatformSpec, concurrency int) ([]diff.ServiceReport, error) {
	if concurrency < 1 {
		concurrency = 1
	}
	evalCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]diff.ServiceReport, len(pairs))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for i, p := range pairs {
		wg.Add(1)
		go func(idx int, pair compose.TargetPair) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-evalCtx.Done():
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", pair.Service, evalCtx.Err())
					cancel()
				})
				return
			}
			defer func() { <-sem }()

			var oldSnap *diff.ImageSnapshot
			var err error
			if inspector != nil {
				oldSnap, err = inspector.InspectLocalImage(evalCtx, pair.OldRef, plat)
				if err == nil && !oldSnap.PlatformSupported {
					localPlat := "unknown"
					if len(oldSnap.AvailablePlatforms) > 0 && oldSnap.AvailablePlatforms[0].OS != "" {
						localPlat = oci.FormatPlatform(oldSnap.AvailablePlatforms[0])
					}
					errOnce.Do(func() {
						firstErr = fmt.Errorf("service %s (%s): local daemon image platform %s does not match target platform %s", pair.Service, pair.OldRef, localPlat, oci.FormatPlatform(plat))
						cancel()
					})
					return
				}
			} else {
				oldSnap, err = client.FetchSnapshot(evalCtx, pair.OldRef)
			}
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", pair.Service, err)
					cancel()
				})
				return
			}
			newSnap, err := client.FetchSnapshot(evalCtx, pair.NewRef)
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", pair.Service, err)
					cancel()
				})
				return
			}
			findings := diff.Evaluate(oldSnap, newSnap, pair.Spec)
			sameDigest := (oldSnap.IndexDigest != "" && oldSnap.IndexDigest == newSnap.IndexDigest) ||
				(oldSnap.ManifestDigest != "" && oldSnap.ManifestDigest == newSnap.ManifestDigest)
			needsSort := false
			if kbEngine != nil && newSnap.PlatformSupported && !sameDigest {
				if kbFindings := kbEngine.Evaluate(oldSnap, newSnap, pair.Spec); len(kbFindings) > 0 {
					findings = append(findings, kbFindings...)
					needsSort = true
				}
			}
			if scanner != nil && newSnap.PlatformSupported {
				if adv := scanner.Scan(evalCtx, oldSnap, newSnap, pair.Spec); len(adv) > 0 {
					findings = append(findings, adv...)
					needsSort = true
				}
			}
			if needsSort {
				sortFindings(findings)
			}
			results[idx] = diff.ServiceReport{
				Service:  pair.Service,
				OldRef:   pair.OldRef,
				OldSrc:   oldSnap.Source,
				NewRef:   pair.NewRef,
				NewSrc:   newSnap.Source,
				Findings: findings,
			}
		}(i, p)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func sortFindings(findings []diff.Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return findings[i].Severity > findings[j].Severity
		}
		if findings[i].RuleID != findings[j].RuleID {
			return findings[i].RuleID < findings[j].RuleID
		}
		return findings[i].Summary < findings[j].Summary
	})
}

func loadIgnoreForMode(ctx context.Context, gitBase, ignorePath, wd string) (config.IgnoreFile, bool, error) {
	if strings.TrimSpace(gitBase) != "" {
		data, found, err := compose.ReadGitBaseFile(ctx, gitBase, ignorePath, wd)
		if err != nil {
			return config.IgnoreFile{}, false, err
		}
		if !found {
			return config.IgnoreFile{}, false, nil
		}
		cfg, err := config.ParseIgnoreBytes(gitBase+":"+filepath.ToSlash(ignorePath), data)
		if err != nil {
			return config.IgnoreFile{}, false, err
		}
		return cfg, true, nil
	}
	return config.LoadIgnoreFile(ignorePath)
}

func discoverIgnoreForMode(ctx context.Context, gitBase string, dirs ...string) (config.IgnoreFile, string, error) {
	if strings.TrimSpace(gitBase) == "" {
		return config.DiscoverAndLoadContext(ctx, dirs...)
	}
	repoWD := ""
	for _, d := range dirs {
		if strings.TrimSpace(d) != "" {
			repoWD = filepath.Clean(d)
			break
		}
	}
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return config.IgnoreFile{}, "", err
			}
		}
		if strings.TrimSpace(dir) == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if seen[cleanDir] {
			continue
		}
		seen[cleanDir] = true

		candidate := filepath.Join(cleanDir, config.DefaultIgnoreFileName)
		cfg, found, err := loadIgnoreForMode(ctx, gitBase, candidate, repoWD)
		if err != nil {
			return config.IgnoreFile{}, "", err
		}
		if found {
			return cfg, candidate, nil
		}
	}
	return config.IgnoreFile{}, "", nil
}

func formatSuppressedSummary(suppressed []diff.SuppressedFinding) string {
	const maxItems = 10
	parts := make([]string, 0, min(len(suppressed), maxItems)+1)
	for i, s := range suppressed {
		if i >= maxItems {
			parts = append(parts, fmt.Sprintf("+%d more", len(suppressed)-maxItems))
			break
		}
		label := fmt.Sprintf("%s[%s]", s.RuleID, s.Severity.String())
		if s.Service != "" {
			label = s.Service + ":" + label
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, ", ")
}
