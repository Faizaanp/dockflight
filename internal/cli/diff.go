package cli

import (
	"io"

	"github.com/faizaanp/dockflight/internal/diff"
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
			plat := oci.DefaultPlatform()
			if gf.Platform != "" {
				var err error
				plat, err = oci.ParsePlatform(gf.Platform)
				if err != nil {
					return err
				}
			}
			client, err := oci.NewClient(oci.ClientOptions{Platform: plat, NoCache: gf.NoCache})
			if err != nil {
				return err
			}
			oldSnap, err := client.FetchSnapshot(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			newSnap, err := client.FetchSnapshot(cmd.Context(), args[1])
			if err != nil {
				return err
			}
			findings := diff.Evaluate(oldSnap, newSnap, nil)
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
