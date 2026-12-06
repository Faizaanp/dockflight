package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/faizaanp/dockflight/internal/compose"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/output"
	"github.com/spf13/cobra"
)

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

			plat := oci.DefaultPlatform()
			if gf.Platform != "" {
				var err error
				plat, err = oci.ParsePlatform(gf.Platform)
				if err != nil {
					return err
				}
			}

			loadOpts := compose.LoadOptions{Files: files, EnvFile: envFile, Stderr: stderr}
			var pairs []compose.TargetPair
			var displayPath string
			var err error
			switch {
			case len(targets) > 0:
				var specs map[string]*diff.ServiceSpec
				specs, displayPath, err = compose.LoadSpecs(cmd.Context(), loadOpts)
				if err == nil {
					pairs, err = compose.ResolveTargetFlagPairs(specs, targets)
				}
			case baseFile != "":
				baseOpts := compose.LoadOptions{Files: []string{baseFile}, EnvFile: envFile, Stderr: stderr}
				pairs, displayPath, err = compose.ResolveBaseFilePairs(cmd.Context(), baseOpts, loadOpts)
			case gitBase != "":
				pairs, displayPath, err = compose.ResolveGitBasePairs(cmd.Context(), gitBase, loadOpts)
			}
			if err != nil {
				return err
			}

			client, err := oci.NewClient(oci.ClientOptions{Platform: plat, NoCache: gf.NoCache})
			if err != nil {
				return err
			}

			svcReports, err := evaluatePairsConcurrently(cmd.Context(), client, pairs, gf.Concurrency)
			if err != nil {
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
	cmd.Flags().StringSliceVarP(&files, "file", "f", nil, "Compose file path(s)")
	cmd.Flags().StringArrayVar(&targets, "target", nil, "Target service update: svc=image[:tag] or svc=:tag (repeatable)")
	cmd.Flags().StringVar(&baseFile, "base-file", "", "Compare against a previous Compose file")
	cmd.Flags().StringVar(&gitBase, "git-base", "", "Compare against Compose file at a git ref (e.g. origin/main)")
	cmd.Flags().StringVar(&envFile, "env-file", "", "Alternate project .env file for interpolation")
	return cmd
}

func evaluatePairsConcurrently(ctx context.Context, client *oci.Client, pairs []compose.TargetPair, concurrency int) ([]diff.ServiceReport, error) {
	if concurrency < 1 {
		concurrency = 1
	}
	results := make([]diff.ServiceReport, len(pairs))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once

	for i, p := range pairs {
		wg.Add(1)
		go func(idx int, pair compose.TargetPair) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			oldSnap, err := client.FetchSnapshot(ctx, pair.OldRef)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("service %s: %w", pair.Service, err) })
				return
			}
			newSnap, err := client.FetchSnapshot(ctx, pair.NewRef)
			if err != nil {
				errOnce.Do(func() { firstErr = fmt.Errorf("service %s: %w", pair.Service, err) })
				return
			}
			results[idx] = diff.ServiceReport{
				Service:  pair.Service,
				OldRef:   pair.OldRef,
				OldSrc:   oldSnap.Source,
				NewRef:   pair.NewRef,
				NewSrc:   newSnap.Source,
				Findings: diff.Evaluate(oldSnap, newSnap, pair.Spec),
			}
		}(i, p)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}
