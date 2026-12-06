package compose

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/faizaanp/dockflight/internal/diff"
)

type LoadOptions struct {
	Files      []string
	EnvFile    string
	WorkingDir string
	Stderr     io.Writer
}

var defaultComposeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

func discoverFiles(wd string, explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		out := make([]string, len(explicit))
		for i, f := range explicit {
			if !filepath.IsAbs(f) && wd != "" {
				if _, err := os.Stat(f); err != nil {
					cand := filepath.Join(wd, f)
					if _, err2 := os.Stat(cand); err2 == nil {
						f = cand
					}
				}
			}
			out[i] = f
		}
		return out, nil
	}
	searchDir := wd
	if searchDir == "" {
		searchDir = "."
	}
	for _, name := range defaultComposeNames {
		cand := filepath.Join(searchDir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return []string{cand}, nil
		}
	}
	return nil, fmt.Errorf("no Compose file found (checked %s); pass -f <file>", strings.Join(defaultComposeNames, ", "))
}

func parseEnvKeysOnly(filePath string) (map[string]bool, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	keys := make(map[string]bool)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export"))
		}
		if k, _, ok := strings.Cut(line, "="); ok {
			if key := strings.TrimSpace(k); key != "" {
				keys[key] = true
			}
		} else if line != "" {
			keys[line] = true
		}
	}
	return keys, sc.Err()
}

func extractRawCommand(raw any) []string {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case types.ShellCommand:
		return append([]string(nil), v...)
	case []string:
		return append([]string(nil), v...)
	default:
		var sc types.ShellCommand
		if err := sc.DecodeMapstructure(raw); err == nil {
			return append([]string(nil), sc...)
		}
	}
	return nil
}

func LoadSpecs(ctx context.Context, opts LoadOptions) (map[string]*diff.ServiceSpec, string, error) {
	files, err := discoverFiles(opts.WorkingDir, opts.Files)
	if err != nil {
		return nil, "", err
	}
	wd := opts.WorkingDir
	if wd == "" {
		wd = filepath.Dir(files[0])
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	// Step 1: Load raw model without interpolation or env resolution to preserve
	// literal un-interpolated `command:` tokens (never expanding .env/OS secrets).
	rawPOpts, err := cli.NewProjectOptions(
		files,
		cli.WithWorkingDirectory(wd),
		cli.WithInterpolation(false),
		cli.WithResolvedPaths(false),
		cli.WithConsistency(false),
		cli.WithoutEnvironmentResolution,
		cli.WithoutLabelsResolution,
		cli.WithLoadOptions(loader.WithSkipValidation),
	)
	if err != nil {
		return nil, "", err
	}
	rawModel, err := rawPOpts.LoadModel(ctx)
	if err != nil {
		return nil, "", err
	}
	rawCmdBySvc := make(map[string][]string)
	if svcsMap, ok := rawModel["services"].(map[string]any); ok {
		for svcName, rawSvcAny := range svcsMap {
			if svcMap, ok := rawSvcAny.(map[string]any); ok {
				if rawCmd, hasCmd := svcMap["command"]; hasCmd {
					rawCmdBySvc[svcName] = extractRawCommand(rawCmd)
				}
			}
		}
	}

	// Step 2: Load interpolated project for image/ports/volumes/depends_on,
	// skipping env_file resolution so missing env_files warn instead of failing.
	pOptsFns := []cli.ProjectOptionsFn{
		cli.WithWorkingDirectory(wd),
		cli.WithOsEnv,
		cli.WithInterpolation(true),
		cli.WithResolvedPaths(false),
		cli.WithDiscardEnvFile,
		cli.WithoutEnvironmentResolution,
		cli.WithoutLabelsResolution,
	}
	if opts.EnvFile != "" {
		envPath := opts.EnvFile
		if info, statErr := os.Stat(envPath); statErr != nil || info.IsDir() {
			if !filepath.IsAbs(envPath) && wd != "" {
				cand := filepath.Join(wd, envPath)
				if info2, statErr2 := os.Stat(cand); statErr2 == nil && !info2.IsDir() {
					envPath = cand
					statErr = nil
				}
			}
			if statErr != nil {
				fmt.Fprintf(stderr, "note: --env-file %q not found; continuing without it\n", opts.EnvFile)
				envPath = ""
			}
		}
		if envPath != "" {
			pOptsFns = append(pOptsFns, cli.WithEnvFiles(envPath), cli.WithDotEnv)
		}
	} else {
		dotEnv := filepath.Join(wd, ".env")
		if info, statErr := os.Stat(dotEnv); statErr == nil && !info.IsDir() {
			pOptsFns = append(pOptsFns, cli.WithEnvFiles(dotEnv), cli.WithDotEnv)
		}
	}

	pOpts, err := cli.NewProjectOptions(files, pOptsFns...)
	if err != nil {
		return nil, "", err
	}
	proj, err := cli.ProjectFromOptions(ctx, pOpts)
	if err != nil {
		return nil, "", err
	}

	// Parse service env_file keys ONLY (discarding all values; missing files emit a note).
	envFileKeysBySvc := make(map[string]map[string]bool, len(proj.Services))
	for svcName, svc := range proj.Services {
		keys := make(map[string]bool)
		for _, ef := range svc.EnvFiles {
			efPath := ef.Path
			if !filepath.IsAbs(efPath) {
				efPath = filepath.Join(wd, efPath)
			}
			parsed, efErr := parseEnvKeysOnly(efPath)
			if efErr != nil {
				fmt.Fprintf(stderr, "note: service %s env_file %q not found; continuing\n", svcName, ef.Path)
				continue
			}
			for k := range parsed {
				keys[k] = true
			}
		}
		envFileKeysBySvc[svcName] = keys
	}

	healthDeps := make(map[string][]string)
	for depName, svc := range proj.Services {
		for targetSvc, cond := range svc.DependsOn {
			if cond.Condition == types.ServiceConditionHealthy {
				healthDeps[targetSvc] = append(healthDeps[targetSvc], depName)
			}
		}
	}
	for k := range healthDeps {
		sort.Strings(healthDeps[k])
	}

	displayFile := filepath.Base(files[0])
	out := make(map[string]*diff.ServiceSpec)
	for svcName, svc := range proj.Services {
		if strings.TrimSpace(svc.Image) == "" {
			continue // Skip build-only services
		}
		envKeys := make(map[string]bool)
		for k := range svc.Environment {
			envKeys[k] = true
		}
		for k := range envFileKeysBySvc[svcName] {
			envKeys[k] = true
		}
		var mounts []diff.MountSpec
		for _, v := range svc.Volumes {
			if strings.TrimSpace(v.Target) == "" {
				continue
			}
			mType := v.Type
			if mType == "" {
				mType = "volume"
			}
			mounts = append(mounts, diff.MountSpec{
				Target: path.Clean(v.Target), // POSIX path.Clean ONLY!
				Type:   mType,
			})
		}
		ports := make(map[string]bool)
		for _, p := range svc.Ports {
			if p.Target > 0 {
				proto := strings.ToLower(strings.TrimSpace(p.Protocol))
				if proto == "" {
					proto = "tcp"
				}
				ports[strconv.Itoa(int(p.Target))+"/"+proto] = true
			}
		}
		rawCmd := rawCmdBySvc[svcName]
		hasExplicitCmd := len(rawCmd) > 0 || len(svc.Command) > 0
		out[svcName] = &diff.ServiceSpec{
			Name:                  svcName,
			ComposeFile:           displayFile,
			Image:                 svc.Image,
			Mounts:                mounts,
			ContainerEnvKeys:      envKeys,
			MappedContainerPorts:  ports,
			HasExplicitUser:       strings.TrimSpace(svc.User) != "",
			HasExplicitEntrypoint: len(svc.Entrypoint) > 0,
			HasExplicitCommand:    hasExplicitCmd,
			CommandArgs:           append([]string(nil), rawCmd...),
			HasExplicitWorkdir:    strings.TrimSpace(svc.WorkingDir) != "",
			HealthDependents:      healthDeps[svcName],
		}
	}
	return out, displayFile, nil
}
