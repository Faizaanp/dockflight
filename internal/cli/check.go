package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"

	"github.com/faizaanp/dockflight/internal/compose"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/output"
	"github.com/faizaanp/dockflight/internal/releases"
	"github.com/spf13/cobra"
)

var newReleaseScanner = func() *releases.Scanner {
	return releases.NewScanner(releases.ScannerOptions{})
}

func newCheckCmd(gf *GlobalFlags, stdout, stderr io.Writer) *cobra.Command {
	var files []string
	var targets []string
	var baseFile string
	var gitBase string
	var envFile string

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
			if modes == 0 {
				return errors.New("specify --target, --base-file, or --git-base (lockfile/daemon support in v0.3)")
			}
			if modes > 1 {
				return errors.New("--target, --base-file, and --git-base are mutually exclusive")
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

			ctx := cmd.Context()
			if gf.Timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, gf.Timeout)
				defer cancel()
			}

			loadOpts := compose.LoadOptions{Files: files, EnvFile: envFile, Stderr: stderr}
			var pairs []compose.TargetPair
			var displayPath string
			var err error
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
			}
			if err != nil {
				return err
			}

			client, err := oci.NewClient(oci.ClientOptions{
				Platform:  plat,
				NoCache:   gf.NoCache,
				UserAgent: "dockflight/" + Version,
			})
			if err != nil {
				return err
			}

			var scanner *releases.Scanner
			if !gf.NoReleases {
				scanner = newReleaseScanner()
			}

			svcReports, err := evaluatePairsConcurrently(ctx, client, scanner, pairs, gf.Concurrency)
			if err != nil {
				if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
				}
				return err
			}

			code := diff.ComputeExitCode(svcReports, gf.Strict)
			rep := diff.Report{
				Mode:        "check",
				ComposePath: displayPath,
				Platform:    oci.FormatPlatform(plat),
				Services:    svcReports,
				Footer:      diff.MandatoryFooter,
				ExitCode:    code,
			}
			if err := output.Render(stdout, gf.Format, rep, isTTY(stdout)); err != nil {
				return err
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
	return cmd
}

func evaluatePairsConcurrently(ctx context.Context, client *oci.Client, scanner *releases.Scanner, pairs []compose.TargetPair, concurrency int) ([]diff.ServiceReport, error) {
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
				return
			}
			defer func() { <-sem }()

			oldSnap, err := client.FetchSnapshot(evalCtx, pair.OldRef)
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
			if scanner != nil && newSnap.PlatformSupported {
				if adv := scanner.Scan(evalCtx, oldSnap, newSnap, pair.Spec); len(adv) > 0 {
					findings = append(findings, adv...)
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
	return results, nil
}
