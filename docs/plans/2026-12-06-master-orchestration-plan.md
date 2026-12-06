# `dockflight` Master Architecture & Multi-Agent Orchestration Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Coordinate parallel and sequential coding agents across Milestones 1–4 (`v0.1.0` → `v0.4.0`) of `dockflight` (`github.com/faizaanp/dockflight`) using locked canonical Go package contracts so zero interface drift occurs between agents.

**Architecture:** `dockflight` is a modular Go CLI structured around five decoupled internal boundaries: `internal/oci` (shared `remote.Puller` + `singleflight` + atomic content-addressed cache), `internal/compose` (`compose-go/v2` loader + secret-stripping `ServiceSpec` extractor + `--target`/`--base-file`/`--git-base` pair resolver), `internal/diff` (pure deterministic POSIX rule engine operating on `*ImageSnapshot` pairs and optional `*ServiceSpec`), `internal/output` (`table`, `json`, `markdown`, and v0.4 `sarif` formatters with mandatory scope-honesty footer), and `internal/cli` (Cobra commands mapping findings/errors deterministically to exit codes `0 / 1 / 2 / 3`).

**Tech Stack:** Go (`go.mod` managed toolchain `>= 1.25`, auto-switching to `1.26.x` for `compose-go/v2@v2.17+`), `github.com/compose-spec/compose-go/v2`, `github.com/google/go-containerregistry` (`pkg/name`, `pkg/authn`, `pkg/v1`, `pkg/v1/remote`, `pkg/registry`), `golang.org/x/sync/singleflight`, `github.com/spf13/cobra`, `charm.land/lipgloss/v2` (or `github.com/charmbracelet/lipgloss` v1.1.1).

---

## 1. Plan Suite & Milestone Map

I'm using the `writing-plans` skill structure across a multi-plan suite so each subsystem/milestone produces working, independently testable software without overloading an agent's context window:

1. **Master Orchestration Plan (this file):** Canonical data types (`internal/diff/types.go`), cross-package interfaces, subagent parallelization graph, and release Definition-of-Done gates.
2. **[`2026-12-06-m1-v0.1-core-cli.md`](2026-12-06-m1-v0.1-core-cli.md):** Complete TDD task-by-task plan for Milestone 1 (`v0.1.0` Core Registry-Only CLI).
3. **[`2026-12-06-testing-and-corpus-plan.md`](2026-12-06-testing-and-corpus-plan.md):** Live fixture capture (`cmd/capture-fixtures`), `pkg/registry` mock patterns, secret-leak & Windows POSIX path torture tests, benchmarks, and the `< 5%` false-positive patch/minor corpus gate.
4. **[`2026-12-06-m2-v0.2-action-and-launch.md`](2026-12-06-m2-v0.2-action-and-launch.md):** Composite GitHub Action (`action.yml`), advisory GitHub Releases scanner (`internal/releases/`), `vhs` demo GIF, and public launch checklist (`v0.2.0`).
5. **[`2026-12-06-m3-v0.3-lockfile-daemon-packaging.md`](2026-12-06-m3-v0.3-lockfile-daemon-packaging.md):** `dockflight.lock`, `--latest` flavor-preserving semver resolver, `internal/daemon` 1-method inspector, and `.goreleaser.yaml` (`v0.3.0`).
6. **[`2026-12-06-m4-v0.4-scale-kb-sarif.md`](2026-12-06-m4-v0.4-scale-kb-sarif.md):** `--recursive` multi-stack homelab mode, embedded YAML Known-Breaks KB, base-OS/libc shift detector, `.dockflight.yml`, and SARIF v2.1.0 (`v0.4.0`).

---

## 2. Canonical Shared Types (`internal/diff/types.go`)

> **CRITICAL FOR SUBAGENTS:** Lock `internal/diff/types.go` in **M1 Task 1** *before* spawning parallel agents on `internal/oci`, `internal/compose`, `internal/diff`, and `internal/output`. Every package imports `github.com/faizaanp/dockflight/internal/diff` as the leaf domain model—`internal/diff` MUST NOT import `internal/oci`, `internal/compose`, or `internal/output`.

```go
package diff

// Severity orders findings from lowest (Info) to highest (Critical).
type Severity int

const (
	SeverityInfo Severity = iota
	SeverityMedium
	SeverityHigh
	SeverityCritical
)

func (s Severity) String() string {
	switch s {
	case SeverityCritical:
		return "CRITICAL"
	case SeverityHigh:
		return "HIGH"
	case SeverityMedium:
		return "MEDIUM"
	default:
		return "INFO"
	}
}

// PlatformSpec represents a normalized OCI target platform (e.g., linux/amd64, linux/arm64/v8).
type PlatformSpec struct {
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Variant string `json:"variant,omitempty"`
}

// HealthcheckSpec captures normalized OCI healthcheck metadata.
type HealthcheckSpec struct {
	Test        []string `json:"test,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
	IntervalNS  int64    `json:"interval_ns,omitempty"`
	TimeoutNS   int64    `json:"timeout_ns,omitempty"`
	StartPeriod int64    `json:"start_period_ns,omitempty"`
	Retries     int      `json:"retries,omitempty"`
}

// ImageSnapshot is the normalized, layer-free OCI metadata contract of one image reference.
type ImageSnapshot struct {
	Ref                string             `json:"ref"`                  // User-supplied ref, e.g. "postgres:18"
	Registry           string             `json:"registry"`             // Normalized registry host
	Repository         string             `json:"repository"`           // Normalized repo, e.g. "library/postgres"
	Tag                string             `json:"tag,omitempty"`        // Empty if digest-only ref
	HasExplicitTag     bool               `json:"has_explicit_tag"`     // False when bare "postgres" defaulted to "latest"
	IsDigestPinned     bool               `json:"is_digest_pinned"`     // True when "@sha256:..." was supplied
	IndexDigest        string             `json:"index_digest"`         // Top-level manifest/index sha256
	ManifestDigest     string             `json:"manifest_digest"`      // Platform-specific manifest sha256 (empty if platform missing)
	Source             string             `json:"source"`               // "remote" | "cache" | "daemon" (v0.3)
	IsMultiArch        bool               `json:"is_multi_arch"`        // True if top-level descriptor was an OCI/Docker index
	TargetPlatform     PlatformSpec       `json:"target_platform"`      // Requested --platform
	PlatformSupported  bool               `json:"platform_supported"`   // False triggers PLATFORM_DROPPED
	AvailablePlatforms []PlatformSpec     `json:"available_platforms"`  // Populated on multi-arch index or single config
	OS                 string             `json:"os"`                   // From ConfigFile.OS
	Architecture       string             `json:"architecture"`         // From ConfigFile.Architecture
	Variant            string             `json:"variant,omitempty"`    // From ConfigFile.Variant
	Env                map[string]string  `json:"env"`                  // Image default ENV key -> value
	User               string             `json:"user"`                 // Raw Config.User ("" | "999" | "999:999" | "postgres")
	Entrypoint         []string           `json:"entrypoint"`           // Config.Entrypoint
	Cmd                []string           `json:"cmd"`                  // Config.Cmd
	WorkingDir         string             `json:"working_dir"`          // Config.WorkingDir
	Volumes            map[string]bool    `json:"volumes"`              // Cleaned POSIX paths from Config.Volumes
	ExposedPorts       map[string]bool    `json:"exposed_ports"`        // Normalized "<port>/<proto>", e.g. "5432/tcp"
	StopSignal         string             `json:"stop_signal"`          // Raw Config.StopSignal ("" normalized to SIGTERM in rule)
	Healthcheck        *HealthcheckSpec   `json:"healthcheck,omitempty"`
	Labels             map[string]string  `json:"labels,omitempty"`     // OCI labels (used for source repo in v0.2 & base-OS in v0.4)
}

// MountSpec represents one normalized Compose service mount.
type MountSpec struct {
	Target string `json:"target"` // POSIX path.Clean target inside container
	Type   string `json:"type"`   // "bind" | "volume" | "tmpfs"
}

// ServiceSpec holds the secret-free Compose configuration for one service.
// CRITICAL: Never add container env values to this struct—keys only!
type ServiceSpec struct {
	Name                  string          `json:"name"`
	ComposeFile           string          `json:"compose_file"` // Display basename/relpath for evidence lines
	Image                 string          `json:"image"`
	Mounts                []MountSpec     `json:"mounts"`
	ContainerEnvKeys      map[string]bool `json:"container_env_keys"`     // Keys from environment: & env_file: ONLY
	MappedContainerPorts  map[string]bool `json:"mapped_container_ports"` // Normalized "<port>/<proto>", e.g. "80/tcp"
	HasExplicitUser       bool            `json:"has_explicit_user"`
	HasExplicitEntrypoint bool            `json:"has_explicit_entrypoint"`
	HasExplicitCommand    bool            `json:"has_explicit_command"`
	CommandArgs           []string        `json:"command_args,omitempty"` // Only non-sensitive tokens? Wait: store raw command tokens; secret test checks env values
	HasExplicitWorkdir    bool            `json:"has_explicit_workdir"`
	HealthDependents      []string        `json:"health_dependents,omitempty"` // Services with depends_on condition: service_healthy
}

// Finding represents one self-explaining contract collision or diff item.
type Finding struct {
	RuleID         string   `json:"rule_id"`
	Severity       Severity `json:"severity"`
	Service        string   `json:"service,omitempty"` // Empty in standalone `dockflight diff`
	OldRef         string   `json:"old_ref"`
	NewRef         string   `json:"new_ref"`
	Summary        string   `json:"summary"`
	Evidence       []string `json:"evidence"`                  // Bullet lines showing exact old -> new values
	ComposeCollide string   `json:"compose_collide,omitempty"` // e.g. "volumes mount `pgdata:/var/lib/postgresql/data`"
	Impact         string   `json:"impact"`
	Fix            string   `json:"fix,omitempty"`
	DocsURL        string   `json:"docs_url"` // https://github.com/faizaanp/dockflight/blob/main/docs/rules/<RuleID>.md
}

// ServiceReport groups the check result for one service (or standalone diff pair).
type ServiceReport struct {
	Service  string    `json:"service,omitempty"`
	OldRef   string    `json:"old_ref"`
	OldSrc   string    `json:"old_source"`
	NewRef   string    `json:"new_ref"`
	NewSrc   string    `json:"new_source"`
	Findings []Finding `json:"findings"`
}

// Report is the top-level structure consumed by all output formatters.
type Report struct {
	Mode        string          `json:"mode"`                   // "check" | "diff"
	ComposePath string          `json:"compose_path,omitempty"` // e.g. "compose.yaml"
	Platform    string          `json:"platform"`               // e.g. "linux/amd64"
	Services    []ServiceReport `json:"services"`
	Footer      string          `json:"footer"`                 // Mandatory honesty footer
	ExitCode    int             `json:"exit_code"`
}
```

---

## 3. Cross-Package Interfaces (Frozen Contracts)

Once `internal/diff/types.go` exists (M1 Task 1), four subagents can build `internal/oci`, `internal/compose`, `internal/diff`, and `internal/output` **simultaneously** against these exact Go signatures:

### 3.1 `internal/oci` Contract
```go
package oci

import (
	"context"
	"github.com/faizaanp/dockflight/internal/diff"
)

type ClientOptions struct {
	Platform  diff.PlatformSpec // Default: DefaultPlatform() -> linux/<GOARCH>[/v8]
	CacheDir  string            // Default: filepath.Join(os.UserCacheDir(), "dockflight")
	NoCache   bool              // --no-cache bypasses disk reads/writes
	UserAgent string            // "dockflight/v0.1.0"
}

type SnapshotFetcher interface {
	FetchSnapshot(ctx context.Context, rawRef string) (*diff.ImageSnapshot, error)
}

func DefaultPlatform() diff.PlatformSpec
func ParsePlatform(s string) (diff.PlatformSpec, error)
func NewClient(opts ClientOptions) (*Client, error)
func (c *Client) FetchSnapshot(ctx context.Context, rawRef string) (*diff.ImageSnapshot, error)
```

### 3.2 `internal/compose` Contract
```go
package compose

import (
	"context"
	"io"
	"github.com/faizaanp/dockflight/internal/diff"
)

type LoadOptions struct {
	Files      []string  // -f repeatable; empty triggers default discovery order
	EnvFile    string    // --env-file optional override
	WorkingDir string    // Defaults to "."
	Stderr     io.Writer // Receives non-fatal missing .env / env_file warnings
}

type TargetPair struct {
	Service string
	OldRef  string
	NewRef  string
	Spec    *diff.ServiceSpec // Always populated from the NEW Compose project
}

func LoadSpecs(ctx context.Context, opts LoadOptions) (map[string]*diff.ServiceSpec, string, error)
func ResolveTargetFlagPairs(specs map[string]*diff.ServiceSpec, targets []string) ([]TargetPair, error)
func ResolveBaseFilePairs(ctx context.Context, baseOpts, newOpts LoadOptions) ([]TargetPair, string, error)
func ResolveGitBasePairs(ctx context.Context, gitRef string, newOpts LoadOptions) ([]TargetPair, string, error)
```

### 3.3 `internal/diff` Engine Contract
```go
package diff

const MandatoryFooter = "Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal).\nNot checked: application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes."

// Evaluate runs fast-path digest check, standalone diff (when spec == nil), or Rules 1–14 (when spec != nil).
func Evaluate(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding

// ComputeExitCode maps findings and --strict deterministically to 0, 1, or 2 (runtime errors exit 3 in CLI).
func ComputeExitCode(reports []ServiceReport, strict bool) int
```

### 3.4 `internal/output` Formatter Contract
```go
package output

import (
	"io"
	"github.com/faizaanp/dockflight/internal/diff"
)

func Render(w io.Writer, format string, report diff.Report, color bool) error
```

---

## 4. Subagent Execution Graph & Parallelization Strategy

When an orchestrator agent executes these plans via `invoke_subagent` (with `Workspace: "branch"` or sequential `Workspace: "inherit"`), follow this dependency DAG:

```mermaid
flowchart TD
    T1["M1 Task 1: go.mod + internal/diff/types.go + ExitCode"] --> T2["M1 Task 2: Fixture Capture + Deterministic Test Fixtures"]
    T1 --> A_OCI["Worker A: internal/oci (M1 Task 3)"]
    T1 --> A_CMP["Worker B: internal/compose + git (M1 Task 4)"]
    T2 --> A_ENG["Worker C: internal/diff Rules 1-14 (M1 Tasks 5-6)"]
    T1 --> A_OUT["Worker D: internal/output + docs/rules (M1 Tasks 7 & 9)"]
    A_OCI --> T8["M1 Task 8: internal/cli + cmd/dockflight Integration"]
    A_CMP --> T8
    A_ENG --> T8
    A_OUT --> T8
    T8 --> T10["M1 Task 10: CI Workflow + Corpus & Secret Torture Gate -> Tag v0.1.0"]
    T10 --> M2_ACT["M2 Worker A: Composite GitHub Action (action.yml)"]
    T10 --> M2_REL["M2 Worker B: internal/releases Advisory Scanner"]
    M2_ACT --> M2_LAUNCH["M2 Launch Gate: VHS Demo GIF + README + Tag v0.2.0"]
    M2_REL --> M2_LAUNCH
    M2_LAUNCH --> M3["Milestone 3 (v0.3.0): Lockfile + --latest + Daemon + GoReleaser"]
    M3 --> M4["Milestone 4 (v0.4.0): --recursive + Known-Breaks KB + Base-OS + SARIF"]
```

### Subagent Dispatch Rules
- **Sequential Mode (Safest on single workspace):** Execute M1 Tasks 1 → 10 sequentially in `e:\project\Dockflight`, running `go test ./...` and committing after every task.
- **Parallel Subagent Mode (Fastest):**
  1. Complete **M1 Task 1** and **M1 Task 2** on `main` first and commit.
  2. Spawn up to 4 subagents with `Workspace: "branch"`, assigning strictly disjoint directories (`internal/oci/`, `internal/compose/`, `internal/diff/`, `internal/output/` + `docs/rules/`). Forbid each worker from editing files outside its assigned package.
  3. Merge all 4 branches, then run **M1 Task 8** (`internal/cli/` + `cmd/dockflight/main.go`) and **M1 Task 10** (`.github/workflows/ci.yml` + end-to-end verification).

---

## 5. Milestone Definition-of-Done (DoD) Checklists

- [ ] **Milestone 1 (`v0.1.0`) Gate:**
  - `go vet ./...` passes with zero warnings; `grep -rn "path/filepath" internal/diff` returns empty.
  - All 12 mandatory M1 unit tests in `internal/diff/engine_test.go` pass.
  - Secret-leak sentinel test proves `.env` / `environment:` / `env_file:` secret values never appear in `table`, `json`, or `markdown`.
  - Offline `pkg/registry` tests verify `HEAD` digest lookup, `405 -> GET` fallback, `singleflight` deduplication, atomic cache hits, and `404`/`401`/`429` exit-`3` messages.
  - CI passes on **both** `ubuntu-latest` and `windows-latest` including `go test -bench=.`.
- [ ] **Milestone 2 (`v0.2.0` — Public Launch) Gate:**
  - Composite `action.yml` works on default shallow `actions/checkout@v4` PRs (`fetch-depth: 1`) by auto-fetching `github.event.pull_request.base.sha` and updating a single sticky PR comment.
  - `internal/releases` emits strictly `INFO`/`MEDIUM` advisory findings (never `CRITICAL`), respects `--no-releases`, and gracefully degrades on API errors or missing `org.opencontainers.image.source`.
  - False-positive patch/minor corpus firing rate `< 5%`.
  - 15-second `vhs` demo GIF recorded and embedded in `README.md`.
- [ ] **Milestone 3 (`v0.3.0`) Gate:**
  - `dockflight lock` writes deterministic `dockflight.lock`; bare `dockflight check` compares against lockfile or optional local daemon.
  - `dockflight check --latest` preserves tag suffixes (`17-alpine` → `18-alpine`, never `18-bookworm`).
  - `.goreleaser.yaml` dry-run (`goreleaser release --snapshot --clean`) builds Linux/macOS/Windows archives + GHCR image.
- [ ] **Milestone 4 (`v0.4.0`) Gate:**
  - `--recursive` scans multi-folder stacks concurrently using the single shared `oci.Client`.
  - Embedded YAML Known-Breaks KB catches all 10 seeded app-level breaks (`traefik` v2→v3, `nextcloud` skipped major, `immich`, `paperless-ngx`, `authentik`, etc.).
  - `--format sarif` validates against SARIF 2.1.0 schema; `.dockflight.yml` suppresses muted rules cleanly with audit count in footer.
