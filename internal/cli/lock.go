package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/faizaanp/dockflight/internal/compose"
	"github.com/faizaanp/dockflight/internal/diff"
	"github.com/faizaanp/dockflight/internal/lock"
	"github.com/faizaanp/dockflight/internal/oci"
	"github.com/faizaanp/dockflight/internal/output"
	"github.com/spf13/cobra"
)

func newLockCmd(gf *GlobalFlags, stdout, stderr io.Writer) *cobra.Command {
	var files []string
	var envFile string
	var lockPath string

	cmd := &cobra.Command{
		Use:   "lock",
		Short: "Pin current Compose service image digests to dockflight.lock",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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

			lockfileChanged := cmd.Flags().Changed("lockfile")
			if lockfileChanged && strings.TrimSpace(lockPath) == "" {
				return errors.New("--lockfile cannot be empty")
			}

			ctx := cmd.Context()
			if gf.Timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, gf.Timeout)
				defer cancel()
			}

			loadOpts := compose.LoadOptions{Files: files, EnvFile: envFile, Stderr: stderr}
			specs, _, err := compose.LoadSpecs(ctx, loadOpts)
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

			resolvedLockPath, err := resolveLockfilePath(files, lockPath, lockfileChanged)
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

			lockedServices, err := fetchLockedServicesConcurrently(ctx, client, specs, plat, gf.Concurrency)
			if err != nil {
				if gf.Timeout > 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("command timed out after %s (adjust with --timeout): %w", gf.Timeout, err)
				}
				return err
			}

			platStr := oci.FormatPlatform(plat)
			lf := lock.File{
				Version:  lock.CurrentVersion,
				Platform: platStr,
				Services: lockedServices,
			}
			if err := lock.Write(resolvedLockPath, lf); err != nil {
				return err
			}

			if strings.EqualFold(strings.TrimSpace(gf.Format), "json") {
				enc := json.NewEncoder(stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(lf)
			}
			fmt.Fprintf(stdout, "Locked %d service(s) for %s -> %s\n", len(lockedServices), platStr, resolvedLockPath)
			return nil
		},
	}

	cmd.Flags().StringArrayVarP(&files, "file", "f", nil, "Compose file path(s)")
	cmd.Flags().StringVar(&envFile, "env-file", "", "Alternate project .env file for interpolation (default .env)")
	cmd.Flags().StringVar(&lockPath, "lockfile", "", "Output lockfile path (default <compose-dir>/dockflight.lock)")
	return cmd
}

func resolveLockfilePath(files []string, explicitLockfile string, lockfileChanged bool) (string, error) {
	if lockfileChanged {
		return strings.TrimSpace(explicitLockfile), nil
	}
	resolvedFiles, err := compose.DiscoverFiles("", files)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(resolvedFiles[0]), lock.DefaultFileName), nil
}

func fetchLockedServicesConcurrently(ctx context.Context, client *oci.Client, specs map[string]*diff.ServiceSpec, plat diff.PlatformSpec, concurrency int) (map[string]lock.LockedService, error) {
	if concurrency < 1 {
		concurrency = 1
	}

	names := make([]string, 0, len(specs))
	for name := range specs {
		names = append(names, name)
	}
	sort.Strings(names)

	type entry struct {
		name   string
		locked lock.LockedService
	}
	entries := make([]entry, len(names))

	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	platStr := oci.FormatPlatform(plat)

	for i, svcName := range names {
		spec := specs[svcName]
		wg.Add(1)
		go func(idx int, name string, sp *diff.ServiceSpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-fetchCtx.Done():
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", name, fetchCtx.Err())
					cancel()
				})
				return
			}
			defer func() { <-sem }()

			snap, err := client.FetchSnapshot(fetchCtx, sp.Image)
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s: %w", name, err)
					cancel()
				})
				return
			}
			if !snap.PlatformSupported {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s (%s): target platform %s not supported by image", name, sp.Image, platStr)
					cancel()
				})
				return
			}
			if strings.TrimSpace(snap.IndexDigest) == "" {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("service %s (%s): resolved empty index digest", name, sp.Image)
					cancel()
				})
				return
			}

			entries[idx] = entry{
				name: name,
				locked: lock.LockedService{
					Image:          sp.Image,
					IndexDigest:    snap.IndexDigest,
					ManifestDigest: snap.ManifestDigest,
				},
			}
		}(i, svcName, spec)
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	out := make(map[string]lock.LockedService, len(entries))
	for _, e := range entries {
		out[e.name] = e.locked
	}
	return out, nil
}
