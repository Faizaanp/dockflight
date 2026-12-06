# AGENTS.md — `dockflight` Engineering & Agent Execution Guide

> **Start here before writing any code.** Every human developer, autonomous coding agent, or subagent working in `e:\project\Dockflight` MUST follow these invariants and execute work strictly through the plans in [`docs/plans/`](docs/plans/).

## 1. What `dockflight` Is (and Is Not)

- **One-liner:** Compose-aware OCI image-contract diff, run before you update.
- **Module path:** `github.com/faizaanp/dockflight`
- **Language:** Go 1.25+ (with Go toolchain auto-upgrade allowed if `compose-go/v2` requires a newer point release, or pinned cleanly in `go.mod`)
- **License:** MIT
- **Scope honesty invariant:**
  - **DO say:** *"Catches image-contract changes that collide with your Compose setup: data paths, UID, dropped platforms, entrypoint/cmd, ports, env defaults, healthchecks."*
  - **NEVER say:** *"Safe to update"* or *"prevents all broken updates"*.
  - **Mandatory report footer** on **every** `table`, `json`, and `markdown` output:
    > `Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal). Not checked: application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes.`

---

## 2. Locked Owner Decisions (v2.3 Final)

1. **Module & GitHub Repository:** `github.com/faizaanp/dockflight` (all rule documentation URLs resolve to `https://github.com/faizaanp/dockflight/blob/main/docs/rules/<RULE_ID>.md`).
2. **Scope of `dockflight check` in v0.1/v0.2:** Checks **only** services explicitly named via `--target` or whose `image:` changed in `--base-file` / `--git-base` (evaluating rules against the **new** Compose `ServiceSpec` and cleanly skipping newly added services or `build:`-only services). Running `dockflight check` with none of `--target`, `--base-file`, or `--git-base` in v0.1/v0.2 exits `3` with:
   `specify --target, --base-file, or --git-base (lockfile/daemon support in v0.3)`
3. **Unpinned `:latest` behavior:** Emits `UNPINNED_TAG` at severity `INFO`. Because `--strict` only escalates `MEDIUM` to exit code `1`, `UNPINNED_TAG` **never** causes a non-zero exit code even under `--strict`.

---

## 3. Non-Negotiable Implementation Guardrails

Every PR, commit, and subagent task MUST pass this 8-point checklist:

1. **POSIX Container Paths Only (Windows Host Safety):**
   - Container paths (`/var/lib/postgresql/data`, volume targets, `WORKDIR`, `ENV` values) **MUST** use Go's `path` package (`path.Clean`, `path.Join`).
   - **NEVER** import `path/filepath` inside `internal/diff/`! `path/filepath` is allowed **only** for host OS paths (Compose file paths on disk, `os.UserCacheDir()` cache files, git repo root paths converted with `filepath.ToSlash`).
2. **Segment-Boundary Mount Matching:**
   - `isWithinMount(containerPath, mountTarget)` cleans both with `path.Clean`. If `cleanMount == "/"`, return `true`; else return `cleanPath == cleanMount || strings.HasPrefix(cleanPath, cleanMount+"/")`. Never use raw `strings.HasPrefix(cleanPath, cleanMount)` (`/var/lib/postgresql-backup` must NOT match `/var/lib/postgresql`).
3. **Zero Secret Persistence in Memory or Output:**
   - `ServiceSpec` stores `ContainerEnvKeys map[string]bool` (**keys only**, populated strictly from service `environment:` and `env_file:`, **never** from project `.env` interpolation vars).
   - Discard all user environment **values** inside `internal/compose/loader.go` immediately after `compose-go/v2` resolves `${VAR}` interpolation in `image:`, `ports:`, `volumes:`, and `command:`.
4. **Target Platform Default:**
   - Default `--platform` is `linux/<runtime.GOARCH>` (with variant `v8` when `GOARCH == "arm64"`). **Never** default OS to `runtime.GOOS` (`windows` or `darwin`).
5. **Registry Efficiency & Quota Safety:**
   - Construct **one** shared `*remote.Puller` (`remote.NewPuller(...)`) per CLI invocation so Bearer tokens and HTTP/2 connections are reused across goroutines.
   - Deduplicate concurrent image fetches with `golang.org/x/sync/singleflight`.
   - Resolve tag digests with `puller.Head(ctx, ref)` first (zero Docker Hub pull quota impact), falling back transparently to `puller.Get(ctx, ref)` on HTTP `405 Method Not Allowed` or `501 Not Implemented`.
   - Cache **only** immutable content-addressed mappings (`indexDigest+platform -> manifestDigest` and `manifestDigest -> configJSON`) via temp-file + atomic rename. **Never** cache `tag -> digest` on disk across invocations.
6. **Deterministic Exit Codes (Never Fail Open):**
   - `0`: Zero findings, or max severity is `INFO`, or max severity is `MEDIUM` without `--strict`.
   - `1`: Max severity is `HIGH`, or max severity is `MEDIUM` with `--strict`.
   - `2`: At least one `CRITICAL` finding.
   - `3`: Any runtime, CLI flag, YAML parse, git error, `404`/`MANIFEST_UNKNOWN`, `401`/`UNAUTHORIZED`, or `429`/`TOOMANYREQUESTS` error.
7. **No Deprecated Docker SDK:**
   - v0.1 and v0.2 are 100% daemon-free.
   - In v0.3 (`internal/daemon/`), **never** import deprecated `github.com/docker/docker`. Use either `os/exec` (`docker image inspect` / `podman image inspect`) or `github.com/moby/moby/client` + `github.com/moby/moby/api` behind a 1-method interface.
8. **Strict TDD & Offline Determinism:**
   - Unit and integration tests in `go test ./...` must run 100% offline using `testdata/configs/*.json` and `github.com/google/go-containerregistry/pkg/registry` (`httptest.NewServer(registry.New())`). Live network calls belong exclusively behind `//go:build live` or `cmd/capture-fixtures`.

---

## 4. Plan Suite Index (Read in Order)

| Order | Document | Purpose | When to Read |
|---|---|---|---|
| 0 | [`docs/SPEC.md`](docs/SPEC.md) | Frozen Product & Engineering Spec v2.3 | Reference at any time for product rules & rationale |
| 1 | [`docs/plans/2026-12-06-master-orchestration-plan.md`](docs/plans/2026-12-06-master-orchestration-plan.md) | Master Architecture, Canonical Go Interfaces & Subagent Execution Graph | **Read first** before dispatching agents or starting any milestone |
| 2 | [`docs/plans/2026-12-06-m1-v0.1-core-cli.md`](docs/plans/2026-12-06-m1-v0.1-core-cli.md) | **Milestone 1 (`v0.1.0`)** Bite-Sized Step-by-Step TDD Plan | Active implementation plan for `v0.1.0` |
| 3 | [`docs/plans/2026-12-06-testing-and-corpus-plan.md`](docs/plans/2026-12-06-testing-and-corpus-plan.md) | Day-1 Live Fixture Capture, Security Torture Tests, Benchmarks & 5% False-Positive Corpus | Run alongside M1 Task 2 and before cutting every release tag |
| 4 | [`docs/plans/2026-12-06-m2-v0.2-action-and-launch.md`](docs/plans/2026-12-06-m2-v0.2-action-and-launch.md) | **Milestone 2 (`v0.2.0`)** GitHub Action, Advisory Release Scanner & Public Launch | Execute immediately after `v0.1.0` passes all gates |
| 5 | [`docs/plans/2026-12-06-m3-v0.3-lockfile-daemon-packaging.md`](docs/plans/2026-12-06-m3-v0.3-lockfile-daemon-packaging.md) | **Milestone 3 (`v0.3.0`)** `dockflight.lock`, `--latest`, Daemon Mode & GoReleaser | Execute after `v0.2.0` public launch |
| 6 | [`docs/plans/2026-12-06-m4-v0.4-scale-kb-sarif.md`](docs/plans/2026-12-06-m4-v0.4-scale-kb-sarif.md) | **Milestone 4 (`v0.4.0`)** `--recursive`, Known-Breaks KB, Base-OS Shift, `.dockflight.yml` & SARIF | Execute after `v0.3.0` |

---

## 5. Standard Commands for Agents

```powershell
# Run all offline unit + golden tests with race detector (Linux/macOS) or standard (Windows without CGO)
go test ./... -v

# Run static analysis + forbid path/filepath in internal/diff
go vet ./...

# Run warm-cache & rule-engine benchmarks
go test ./internal/diff/... ./internal/oci/... -bench=. -benchmem

# Capture/refresh real OCI config fixtures (requires network, manual/opt-in only)
go run ./cmd/capture-fixtures -out testdata/configs
```
