package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/kb"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/output"
	"github.com/spf13/cobra"
)

func newDiffCmd(gf *GlobalFlags, stdout, _ io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "diff <imageA> <imageB>",
		Short: "Raw OCI contract diff between any two image references (no Compose file)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			kbEngine, err := kb.LoadEmbedded()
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
			oldSnap, err := client.FetchSnapshot(ctx, args[0])
			if err != nil {
				if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
				}
				return err
			}
			newSnap, err := client.FetchSnapshot(ctx, args[1])
			if err != nil {
				if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
				}
				return err
			}
			findings := diff.Evaluate(oldSnap, newSnap, nil)
			sameDigest := (oldSnap.IndexDigest != "" && oldSnap.IndexDigest == newSnap.IndexDigest) ||
				(oldSnap.ManifestDigest != "" && oldSnap.ManifestDigest == newSnap.ManifestDigest)
			if kbEngine != nil && newSnap.PlatformSupported && !sameDigest {
				if kbFindings := kbEngine.Evaluate(oldSnap, newSnap, nil); len(kbFindings) > 0 {
					findings = append(findings, kbFindings...)
					sortFindings(findings)
				}
			}
			svcRep := []diff.ServiceReport{{
				OldRef:   args[0],
				OldSrc:   oldSnap.Source,
				NewRef:   args[1],
				NewSrc:   newSnap.Source,
				Findings: findings,
			}}
			code := diff.ComputeExitCode(svcRep, gf.Strict)
			rep := diff.Report{
				Mode:     "diff",
				Platform: oci.FormatPlatform(plat),
				Services: svcRep,
				Footer:   diff.MandatoryFooter,
				ExitCode: code,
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
}
