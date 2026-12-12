package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"
)

// Version is the semantic version reported by --version and HTTP User-Agent.
var Version = "v0.4.0"

type GlobalFlags struct {
	Format      string
	Platform    string
	Strict      bool
	NoCache     bool
	NoReleases  bool
	Concurrency int
	Timeout     time.Duration
}

type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *codedError) Unwrap() error { return e.err }

// Run executes the CLI and returns deterministic exit codes 0, 1, 2, or 3.
func Run(args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--version" {
			fmt.Fprintf(stdout, "dockflight version %s\n", Version)
			return 0
		}
	}

	gf := &GlobalFlags{}
	root := &cobra.Command{
		Use:           "dockflight",
		Short:         "Compose-aware OCI image-contract diff, run before you update",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.PersistentFlags().Bool("version", false, "Print dockflight version and exit")
	root.PersistentFlags().StringVar(&gf.Format, "format", "table", "Output format: table, json, markdown, or sarif")
	root.PersistentFlags().StringVar(&gf.Platform, "platform", "", "Target container platform (default linux/<GOARCH>)")
	root.PersistentFlags().BoolVar(&gf.Strict, "strict", false, "Exit 1 on MEDIUM findings")
	root.PersistentFlags().BoolVar(&gf.NoCache, "no-cache", false, "Bypass local digest cache")
	root.PersistentFlags().BoolVar(&gf.NoReleases, "no-releases", false, "Skip advisory GitHub release-notes lookup")
	root.PersistentFlags().IntVar(&gf.Concurrency, "concurrency", 4, "Max concurrent registry checks")
	root.PersistentFlags().DurationVar(&gf.Timeout, "timeout", 60*time.Second, "Overall command timeout (0 disables)")

	root.AddCommand(newDiffCmd(gf, stdout, stderr), newCheckCmd(gf, stdout, stderr), newLockCmd(gf, stdout, stderr))
	root.SetArgs(args)

	if err := root.Execute(); err != nil {
		var ce *codedError
		if errors.As(err, &ce) {
			if ce.err != nil {
				fmt.Fprintln(stderr, "error:", ce.err)
			}
			return ce.code
		}
		fmt.Fprintln(stderr, "error:", err)
		return 3
	}
	return 0
}

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && (st.Mode()&os.ModeCharDevice) != 0
}
