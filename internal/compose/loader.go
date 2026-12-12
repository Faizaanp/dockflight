package compose

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/faizaanp/dockflight/internal/diff"
	"go.yaml.in/yaml/v4"
)

type LoadOptions struct {
	Files       []string
	EnvFile     string
	WorkingDir  string
	ContainRoot string // If set, refuse include/extends/env_file paths escaping this root directory
	Stderr      io.Writer
}

var defaultComposeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"}

// DiscoverFiles resolves explicit Compose file paths or discovers default Compose filenames in wd.
func DiscoverFiles(wd string, explicit []string) ([]string, error) {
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

func discoverFiles(wd string, explicit []string) ([]string, error) {
	return DiscoverFiles(wd, explicit)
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
			if key := strings.TrimSpace(k); isValidEnvKey(key) {
				keys[key] = true
			}
		} else if isValidEnvKey(line) {
			keys[line] = true
		}
	}
	return keys, sc.Err()
}

func isValidEnvKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
				return false
			}
		}
	}
	return true
}

var composeVarExprRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:-|-)[^}]*|[:?][^}]*)?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

func collectUnsetVolumeSourceVars(rawModel map[string]any, definedKeys map[string]bool) []string {
	svcsMap, ok := rawModel["services"].(map[string]any)
	if !ok {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	addVars := func(s string) {
		for _, m := range composeVarExprRe.FindAllStringSubmatch(s, -1) {
			if m[2] == ":-" || m[2] == "-" {
				continue // Expression already provides a default value; do not shadow it
			}
			name := m[1]
			if name == "" {
				name = m[3]
			}
			if name == "" || seen[name] || definedKeys[name] {
				continue
			}
			if _, exists := os.LookupEnv(name); exists {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, rawSvcAny := range svcsMap {
		svcMap, ok := rawSvcAny.(map[string]any)
		if !ok {
			continue
		}
		vols, ok := svcMap["volumes"].([]any)
		if !ok {
			continue
		}
		for _, v := range vols {
			switch vt := v.(type) {
			case string:
				if src, _, hasColon := strings.Cut(vt, ":"); hasColon {
					addVars(src)
				}
			case map[string]any:
				if src, ok := vt["source"].(string); ok {
					addVars(src)
				}
			}
		}
	}
	sort.Strings(out)
	return out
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
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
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

	if strings.TrimSpace(opts.ContainRoot) != "" {
		if err := validateComposeContainment(opts.ContainRoot, wd, files); err != nil {
			return nil, "", err
		}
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
	loadedEnvPath := ""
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
			loadedEnvPath = envPath
			pOptsFns = append(pOptsFns, cli.WithEnvFiles(envPath), cli.WithDotEnv)
		}
	} else {
		dotEnv := filepath.Join(wd, ".env")
		if info, statErr := os.Stat(dotEnv); statErr == nil && !info.IsDir() {
			loadedEnvPath = dotEnv
			pOptsFns = append(pOptsFns, cli.WithEnvFiles(dotEnv), cli.WithDotEnv)
		}
	}

	pOpts, err := cli.NewProjectOptions(files, pOptsFns...)
	if err != nil {
		return nil, "", err
	}
	proj, err := cli.ProjectFromOptions(ctx, pOpts)
	if err != nil {
		definedKeys := map[string]bool{}
		if loadedEnvPath != "" {
			if parsed, kErr := parseEnvKeysOnly(loadedEnvPath); kErr == nil {
				definedKeys = parsed
			}
		}
		if unsetVars := collectUnsetVolumeSourceVars(rawModel, definedKeys); len(unsetVars) > 0 {
			fallbackEnv := make([]string, 0, len(unsetVars))
			for _, name := range unsetVars {
				fallbackEnv = append(fallbackEnv, name+"=./dockflight-unset-env")
			}
			retryFns := append([]cli.ProjectOptionsFn(nil), pOptsFns...)
			retryFns = append(retryFns, cli.WithEnv(fallbackEnv))
			if retryOpts, rErr := cli.NewProjectOptions(files, retryFns...); rErr == nil {
				if retryProj, pErr := cli.ProjectFromOptions(ctx, retryOpts); pErr == nil {
					if loadedEnvPath == "" {
						fmt.Fprintf(stderr, "note: .env not found; substituted placeholder host paths for unset volume variable(s): %s\n", strings.Join(unsetVars, ", "))
					} else {
						fmt.Fprintf(stderr, "note: substituted placeholder host paths for unset volume variable(s) missing from %s: %s\n", filepath.Base(loadedEnvPath), strings.Join(unsetVars, ", "))
					}
					proj = retryProj
					err = nil
				}
			}
		}
	}
	if err != nil {
		if loadedEnvPath == "" {
			lowerErr := strings.ToLower(err.Error())
			if strings.Contains(lowerErr, "required variable") ||
				strings.Contains(lowerErr, "is missing a value") ||
				strings.Contains(lowerErr, "is not set") {
				return nil, "", fmt.Errorf("%w (hint: create a .env file or pass --env-file <path>)", err)
			}
		}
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
			if strings.TrimSpace(opts.ContainRoot) != "" && !IsPathWithinRoot(opts.ContainRoot, efPath) {
				return nil, "", fmt.Errorf("service %s env_file %q escapes scan root %q", svcName, ef.Path, opts.ContainRoot)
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

	baseNames := make([]string, len(files))
	for i, f := range files {
		baseNames[i] = filepath.Base(f)
	}
	displayFile := strings.Join(baseNames, ", ")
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
		hasComposeShellHC := false
		if svc.HealthCheck != nil && !svc.HealthCheck.Disable && len(svc.HealthCheck.Test) > 0 {
			first := strings.TrimSpace(svc.HealthCheck.Test[0])
			if first == "CMD-SHELL" || (len(svc.HealthCheck.Test) == 1 && first != "NONE" && first != "CMD") {
				hasComposeShellHC = true
			}
		}
		out[svcName] = &diff.ServiceSpec{
			Name:                       svcName,
			ComposeFile:                displayFile,
			Image:                      svc.Image,
			Mounts:                     mounts,
			ContainerEnvKeys:           envKeys,
			MappedContainerPorts:       ports,
			HasExplicitUser:            strings.TrimSpace(svc.User) != "",
			HasExplicitEntrypoint:      len(svc.Entrypoint) > 0,
			HasExplicitCommand:         hasExplicitCmd,
			CommandArgs:                append([]string(nil), rawCmd...),
			HasExplicitWorkdir:         strings.TrimSpace(svc.WorkingDir) != "",
			HasComposeShellHealthcheck: hasComposeShellHC,
			HealthDependents:           healthDeps[svcName],
		}
	}
	return out, displayFile, nil
}

func validateComposeContainment(containRoot, wd string, files []string) error {
	visited := make(map[string]bool)
	var checkFile func(filePath, baseDir string) error
	checkFile = func(filePath, baseDir string) error {
		p := filePath
		if !filepath.IsAbs(p) && baseDir != "" {
			p = filepath.Join(baseDir, p)
		}
		if !IsPathWithinRoot(containRoot, p) {
			return fmt.Errorf("compose path %q escapes scan root %q", filePath, containRoot)
		}
		absP, err := filepath.Abs(p)
		if err != nil {
			absP = filepath.Clean(p)
		}
		if visited[absP] {
			return nil
		}
		visited[absP] = true

		data, err := os.ReadFile(absP)
		if err != nil {
			return nil // Let compose-go report missing/unreadable files normally
		}
		var doc map[string]any
		if err := yaml.Unmarshal(data, &doc); err != nil || doc == nil {
			return nil // Let compose-go report YAML syntax errors normally
		}
		fileDir := filepath.Dir(absP)

		// 1. Top-level include:
		if incRaw, ok := doc["include"]; ok {
			incPaths, incEnvPaths := extractIncludePaths(incRaw)
			for _, ip := range incPaths {
				if err := checkFile(ip, fileDir); err != nil {
					return fmt.Errorf("include %q: %w", ip, err)
				}
			}
			for _, ep := range incEnvPaths {
				resolved := ep
				if !filepath.IsAbs(resolved) {
					resolved = filepath.Join(fileDir, resolved)
				}
				if !IsPathWithinRoot(containRoot, resolved) {
					return fmt.Errorf("include env_file %q escapes scan root %q", ep, containRoot)
				}
			}
		}

		// 2. Per-service extends.file and env_file:
		if svcs, ok := doc["services"].(map[string]any); ok {
			for svcName, rawSvc := range svcs {
				svcMap, ok := rawSvc.(map[string]any)
				if !ok {
					continue
				}
				if ext, ok := svcMap["extends"].(map[string]any); ok {
					if extFile, ok := ext["file"].(string); ok && strings.TrimSpace(extFile) != "" {
						if err := checkFile(extFile, fileDir); err != nil {
							return fmt.Errorf("service %s extends.file %q: %w", svcName, extFile, err)
						}
					}
				}
				if efRaw, ok := svcMap["env_file"]; ok {
					for _, ep := range extractStringOrPathList(efRaw) {
						resolved := ep
						if !filepath.IsAbs(resolved) {
							resolved = filepath.Join(fileDir, resolved)
						}
						if !IsPathWithinRoot(containRoot, resolved) {
							return fmt.Errorf("service %s env_file %q escapes scan root %q", svcName, ep, containRoot)
						}
					}
				}
			}
		}
		return nil
	}

	for _, f := range files {
		if err := checkFile(f, wd); err != nil {
			return err
		}
	}
	return nil
}

func extractIncludePaths(raw any) (composePaths, envPaths []string) {
	items, ok := raw.([]any)
	if !ok {
		return extractStringOrPathList(raw), nil
	}
	for _, item := range items {
		switch v := item.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				composePaths = append(composePaths, s)
			}
		case map[string]any:
			if p, ok := v["path"]; ok {
				composePaths = append(composePaths, extractStringOrPathList(p)...)
			}
			if ef, ok := v["env_file"]; ok {
				envPaths = append(envPaths, extractStringOrPathList(ef)...)
			}
		}
	}
	return composePaths, envPaths
}

func extractStringOrPathList(raw any) []string {
	switch v := raw.(type) {
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	case []any:
		var out []string
		for _, item := range v {
			switch it := item.(type) {
			case string:
				if s := strings.TrimSpace(it); s != "" {
					out = append(out, s)
				}
			case map[string]any:
				if p, ok := it["path"].(string); ok && strings.TrimSpace(p) != "" {
					out = append(out, strings.TrimSpace(p))
				}
			}
		}
		return out
	}
	return nil
}
