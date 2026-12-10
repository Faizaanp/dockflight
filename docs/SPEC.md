# Project Handoff v2.3: `dockflight`
**Compose-aware OCI image-contract diff, run before you update**

> **One-liner:** *See which image-level contract changes in an update collide with your `docker-compose.yml`, before you pull.*  
> **Language:** Go 1.25+ · **License:** MIT  
> **Status:** Spec audited across 4 engineering passes and all external claims verified (v2.3). Ready to scaffold Milestone 1 (`v0.1.0`).

---

## 0. Changelog Summary (v1 → v2.3)

| # | Area | Final v2.3 Decision |
|---|---|---|
| 1 | **Scope honesty** | Checks **only** the OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal, labels). Mandatory footer on every report states what is *not* checked. |
| 2 | **Severity & exit codes** | Unified scale: `CRITICAL > HIGH > MEDIUM > INFO` mapped deterministically to exit codes `0 / 1 / 2 / 3` (§3). |
| 3 | **CI & no-daemon workflow** | v0.1 runs 100% registry-only. Supports `--target svc=img`, `--base-file <old.yml>`, and `--git-base <ref>` (evaluating collisions against the **new** Compose spec and skipping newly added services cleanly). |
| 4 | **Registry efficiency & resilience** | Single shared `remote.Puller` (reuses auth tokens + HTTP/2), `singleflight` deduplication, **HEAD-first digest check** (falls back to `GET` on `405`/`501` for strict self-hosted proxies), and immutable digest cache (§4). |
| 5 | **Docker v29 SDK deprecation** | No daemon SDK in v0.1. In v0.3, keep behind a 1-method interface using `docker`/`podman image inspect` or `github.com/moby/moby/client` + `github.com/moby/moby/api` (**never** deprecated `github.com/docker/docker`). |
| 6 | **Compose `.env` & Windows path safety** | Only `environment:` and `env_file:` override container `ENV` (not project `.env`). All container path math strictly uses Go's POSIX `path` package (**never** `path/filepath`, which injects `\` on Windows) with segment-boundary mount checks. |
| 7 | **Postgres 18 accuracy** | Verified: Postgres 18's entrypoint **refuses to start loudly** when it detects an old `/var/lib/postgresql/data` mount. Grouped as one `CRITICAL` root-cause finding with actionable fix hints. |
| 8 | **False-positive controls** | Narrowed ignore-list (`*_DOWNLOAD_URL`, not `*_URL`); unmounted runtime paths (`JAVA_HOME`, `PYTHONHOME`) drop to `INFO`; `EXPOSED_PORT_CHANGED` requires `oldSnap` to have declared the port; `MAJOR_VERSION_BUMP` requires matching repo names; cut layer-blind distroless heuristic from v0.1. |
| 9 | **Milestone pacing** | **v0.1** (core CLI) → **v0.2** (GitHub Action + advisory release notes → **public launch**) → **v0.3** (lockfile, `--latest`, daemon mode, GoReleaser) → **v0.4** (`--recursive`, known-breaks KB, base-OS, SARIF). |

---

## 1. Problem & Positioning

Self-hosters and small teams update Compose stacks manually (especially since `containrrr/watchtower` was archived on December 17, 2025) or via Renovate/Dependabot PRs. Nothing checks the *new image's* metadata contract against *their* `docker-compose.yml` before `docker compose pull && docker compose up -d`.

**Existing tools & the verified gap:**
- **Update notifiers (`DIUN`, `What's Up Docker`, `dockcheck`):** Tell you a newer tag exists, not what changed.
- **Auto-updaters (`Watchtower` forks, `Freshdock`):** Pull blindly, or roll back *after* a failed healthcheck (too late if an entrypoint/migration already mutated data).
- **GitOps (`Renovate`, `Dependabot`):** Link generic upstream release notes; blind to your local mounts, ports, or env overrides.
- **Raw image differs (`diffoci`, `crane config | diff`, archived `container-diff`):** Diff two images but know nothing about Compose.
- **Static Compose validators (`docker compose config`, `juanfadev/compose-preflight`, `kost-tech/compose-preflight`):** Only validate your *current* YAML syntax or security posture.

**`dockflight` = an OCI image-contract diff cross-referenced against your Compose file.**
- ✅ Say: *"Catches image-contract changes that collide with your Compose setup: data paths, UID, dropped platforms, entrypoint/cmd, ports, env defaults, healthchecks."*
- ❌ Never say: *"Safe to update"* or *"prevents all broken updates"*.

**Target Personas:**
1. **Homelabbers / self-hosters** running 10–40 Compose services on a VPS, NAS, or Raspberry Pi.
2. **Small DevOps / backend teams** reviewing Renovate/Dependabot image-bump PRs via GitHub Action.
3. **Platform engineers** migrating to minimal/hardened images (`dockflight diff old:tag new:tag`).

---

## 2. Commands & Flags

| Command | Target Release | Behavior |
|---|---|---|
| `dockflight diff <imageA> <imageB>` | **v0.1 (M1)** | Raw OCI contract diff between any two refs (`ServiceSpec == nil`). No Compose file, no daemon. |
| `dockflight check --target svc=img[:tag]` | **v0.1 (M1)** | Loads Compose + `.env`. Compares targeted service(s) in Compose against `--target` (repeatable; also accepts tag-only shorthand `svc=:18`). |
| `dockflight check --base-file <old.yml> [-f <new.yml>]` | **v0.1 (M1)** | Compares every service present in both files whose `image:` changed, evaluating rules against **`<new.yml>`'s `ServiceSpec`** (so PRs that already updated mounts/env alongside the image bump clear `CRITICAL` collisions; stateful DB major upgrades still emit `MAJOR_VERSION_BUMP`). Newly added services are skipped. |
| `dockflight check --git-base <ref>` | **v0.1 (M1)** | Resolves repo-root-relative POSIX path(s) of `-f` via `git rev-parse --show-toplevel` and reads `<ref>:<relpath>` via `git show`. Skips cleanly if the Compose file is brand-new in the branch. |
| `dockflight check` *(no target/base)* | **v0.3 (M3)** | In v0.1/v0.2, exits `3` with hint: `specify --target, --base-file, or --git-base (lockfile/daemon support in v0.3)`. In v0.3, compares against `dockflight.lock` or running daemon digest (catches silent `:latest` rebuilds). |
| `dockflight lock` & `dockflight check --latest` | **v0.3 (M3)** | Writes pinned digests to `dockflight.lock`; discovers newest semver tag preserving flavor suffixes (`-alpine`, `-bookworm`). |

**Flags:**
- `-f, --file <path>` (repeatable; defaults: `compose.yaml`, `compose.yml`, `docker-compose.yml`, `docker-compose.yaml`)
- `--base-file <path>` / `--git-base <git-ref>` (mutually exclusive with `--target`)
- `--env-file <path>` (missing `.env` / `env_file:` prints a stderr note and continues rather than exiting `3`)
- `--format table|json|markdown` (default `table`; `sarif` in v0.4)
- `--platform <os/arch>` (default `linux/<runtime.GOARCH>`, mapping `arm64` with `v8` variant)
- `--strict`, `--no-cache`, `--concurrency N` (default `4`), `--no-releases` (v0.2)

### Reference Terminal Output (Postgres 17 → 18 Catch)
```text
$ dockflight check --target db=postgres:18

Scanning compose.yaml (1 targeted service, platform: linux/amd64)...

  SERVICE   CURRENT               TARGET                STATUS
  db        postgres:17 (remote)  postgres:18 (remote)  ✗ 1 CRITICAL, 1 HIGH

─────────────────────────────────────────────────────────────────────
✗ [CRITICAL] db (postgres:17 → postgres:18) — DATA_PATH_OUTSIDE_MOUNT
  • Env default PGDATA changed: /var/lib/postgresql/data → /var/lib/postgresql/18/docker
  • Declared VOLUME changed:    /var/lib/postgresql/data → /var/lib/postgresql
  • Collides with compose.yaml: volumes mount `pgdata:/var/lib/postgresql/data`
  → Impact: Postgres 18 entrypoint refuses to start when an old /var/lib/postgresql/data mount is present.
  → Fix: Back up first (`pg_dumpall`), then mount `pgdata:/var/lib/postgresql` (or pin `PGDATA=/var/lib/postgresql/data` during transition).
  → Docs: https://github.com/<owner>/dockflight/blob/main/docs/rules/DATA_PATH_OUTSIDE_MOUNT.md

! [HIGH] db (postgres:17 → postgres:18) — MAJOR_VERSION_BUMP
  • Stateful image major version jumped: 17 → 18
  → Impact: Major database upgrades typically require dump/restore or `pg_upgrade`.

Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal).
Not checked: application config syntax, database on-disk migrations, or scripts inside image layers. Read upstream release notes.
Exit code: 2
```

---

## 3. Unified Severity & Exit Codes

| Severity | Meaning |
|---|---|
| `CRITICAL` | Very likely fails to start, loses/orphans data, or has no image for your target platform with *this* Compose file. |
| `HIGH` | Likely breaks behavior or requires manual migration steps with this Compose file. |
| `MEDIUM` | Could matter depending on app invocation or configuration. |
| `INFO` | Contract change that does not collide with your Compose setup, or advisory note. |

| Exit Code | Condition |
|---|---|
| `0` | No findings, or highest finding is `INFO` (or `MEDIUM` without `--strict`) |
| `1` | Highest finding is `HIGH`, or `MEDIUM` with `--strict` |
| `2` | At least one `CRITICAL` finding |
| `3` | Runtime, YAML/git parse, tag not found (`404`/`MANIFEST_UNKNOWN`), auth (`401`), or rate-limit (`429`) error — **never** fails open to `0` |

---

## 4. Architecture & Registry Strategy

```mermaid
flowchart LR
    A["Compose file(s) + --target / --base-file / --git-base"] --> B["Compose Loader (compose-go/v2)"]
    B --> C["New ServiceSpec (env keys only)"]
    B --> R["Target Pair Resolver"]
    R --> O["Shared remote.Puller + singleflight"]
    O -->|"1. HEAD tag -> digest (GET fallback on 405)"| CA["Immutable Digest Cache"]
    CA -->|"2. GET index/manifest + ~5 KB config JSON on miss"| S["ImageSnapshot Pair"]
    S --> E["Rule Engine (*ServiceSpec optional)"]
    C --> E
    S -->|"v0.2: OCI source label"| G["GitHub Releases Scanner (advisory)"]
    G --> E
    E --> F["Formatters (Table / JSON / Markdown) + Mandatory Footer"]
```

### Dependencies (v0.1)
- `github.com/compose-spec/compose-go/v2` — official parser (interpolation, `env_file`, multi-file merge). Skip `build:`-only services (no `image:`), support `tag@sha256:...` and `${VAR:-default}`, and tolerate missing `.env` / `env_file:` files.
- `github.com/google/go-containerregistry` — `name.ParseReference`, `remote.NewPuller` (shared across goroutines so Bearer tokens & HTTP/2 connections are cached!), `authn.DefaultKeychain`, `remote.WithPlatform(...)`, plus **`pkg/registry`** (in-memory registry) for deterministic offline tests.
- `golang.org/x/sync/singleflight` — deduplicates concurrent fetches when multiple services reference the same image.
- `github.com/spf13/cobra`, `github.com/charmbracelet/lipgloss`.

### Registry, Caching & Implementation Safeguards
1. **Platform default:** `linux/<runtime.GOARCH>` (with `v8` variant for `arm64`), never `runtime.GOOS` (`windows`/`darwin`).
2. **HEAD-first with `405` fallback:** Call `puller.Head(ctx, ref)` to resolve the current manifest/index digest without counting toward Docker Hub's pull quota (100 pulls / 6h anonymous; 200 pulls / 6h authenticated Docker Personal). If a strict self-hosted registry/proxy returns HTTP `405` or `501` on `HEAD`, fall back transparently to `puller.Get(ctx, ref)`.
3. **Immutable atomic cache:** Under `os.UserCacheDir()/dockflight/`, cache `indexDigest + platform → manifestDigest` (plus available platform list) and `manifestDigest → configJSON`. Write via temp-file + atomic rename (ignoring benign target-already-exists races on Windows). Never cache `tag → digest` across runs.
4. **Actionable errors (all exit `3`):**
   - `404` / `MANIFEST_UNKNOWN`: print exact missing image:tag.
   - `401` / `UNAUTHORIZED`: name the registry and suggest `docker login` / CI credentials.
   - `429` / `TOOMANYREQUESTS`: cite Docker Hub's 100/6h anonymous vs. 200/6h free authenticated limit and suggest `docker login`.
   - Shallow git clone error on `--git-base`: print exact fix (`git fetch origin <ref> --depth=1` or `fetch-depth: 0` in `actions/checkout`).
5. **Secret hygiene:** Container env **values** from Compose, `.env`, or `env_file:` are discarded during loading—`ServiceSpec` stores **key names only**. Verified by a unit test.

---

## 5. Deterministic Rule Engine (v2.3)

Signature: `Evaluate(oldSnap, newSnap *ImageSnapshot, spec *ServiceSpec) []Finding`
- **Fast-path:** If `oldSnap.Digest == newSnap.Digest` and target platform is supported, skip contract diffing (still emitting `UNPINNED_TAG` `INFO` if either ref is unpinned).
- **Standalone `diff` mode (`spec == nil`):** Reports all contract changes (`PLATFORM_DROPPED`, `VOLUME`, `USER`, `ENTRYPOINT`, `CMD`, `EXPOSE`, `WORKDIR`, `HEALTHCHECK`, `STOPSIGNAL`, non-ignored `ENV` additions/removals/changes, `MAJOR_VERSION_BUMP`, `IMAGE_REPO_CHANGED`, and `UNPINNED_TAG`) without Compose filtering.

**Container Path Helper (Windows-Safe):**
- **CRITICAL IMPLEMENTATION RULE:** Always use Go's POSIX **`path`** package (`path.Clean`), **never `path/filepath`** (which converts `/` to `\` on Windows hosts!).
- `isWithinMount(containerPath, mountTarget string) bool`: clean both with `path.Clean`; if `mountTarget == "/"`, return `true`; otherwise return `cleanPath == cleanMount || strings.HasPrefix(cleanPath, cleanMount+"/")` (prevents `/var/lib/postgresql-backup` from falsely matching `/var/lib/postgresql`).

**Normalized `ServiceSpec` Inputs:**
- `Mounts`: `{Target (path.Clean), Type (bind|volume|tmpfs)}`
- `ContainerEnvKeys`: `map[string]bool` populated **only** from `environment:` and `env_file:` (never project `.env`)
- `MappedContainerPorts`: normalized `<port>/<proto>` (`"8080:80"` → `"80/tcp"`)
- `HasExplicitUser`, `HasExplicitEntrypoint`, `HasExplicitCommand`, `CommandArgs []string`, `HasExplicitWorkdir`, `HealthDependents []string`

**Path-like ENV heuristic:** Key matches `PGDATA`, `DATA_DIR`, `*_DATA`, `*_DATA_DIR`, `*_DIR`, `*_PATH`, `*_HOME`, or value starts with `/` (excluding URLs containing `://`).  
**ENV Noise Ignore-List:** `PATH`, `*_VERSION`, `*_MAJOR`, `*_SHA256`, `*_SHA512`, `*_DOWNLOAD_URL`, `*_DOWNLOAD_SHA`, `*_LLVM_DEPS`, `GPG_KEYS`, `GPG_KEY`, `GOSU_VERSION`, `PG_MAJOR`, `DEBIAN_FRONTEND`, `LANG`, `LC_*`, `TZ`, `BUILD_*`, `SOURCE_*`, and build/provenance suffixes (`*_BUILD*`, `*_SOURCE_*`, `*_COMMIT_SHA`, `*_GIT_*`). *(`*_URL` is NOT ignored so `DATABASE_URL` / `REDIS_URL` changes surface.)*

| # | Rule ID | Severity | Trigger & Exact Preconditions |
|---|---|---|---|
| 1 | `PLATFORM_DROPPED` | **CRITICAL** | Multi-arch index of `newSnap` lacks target `--platform`, **OR** `newSnap` is a single-platform manifest whose `ConfigFile.OS`/`Architecture` doesn't match target `--platform`. |
| 2 | `DATA_PATH_OUTSIDE_MOUNT` *(grouped)* | **CRITICAL** | Path-like `ENV` default changes, key not in `ContainerEnvKeys`, `old` path satisfied `isWithinMount` for a user mount, and `new` path is outside all user mounts. **Groups** any correlated `VOLUME` path change into one finding with multiple evidence lines + remediation hint. |
| 3 | `VOLUME_PATH_CHANGED` | **HIGH** / **MEDIUM** / **INFO** | **HIGH:** Declared `VOLUME` in `oldSnap` is removed in `newSnap` and user mounts that path (unless grouped into Rule 2 or covered by a parent replacement volume inside the same mount). **MEDIUM:** `newSnap` declares a new `VOLUME` not covered by any user mount (`isWithinMount` check), warning of silent anonymous volume creation. **INFO:** Metadata-only `VOLUME` drop where `WORKDIR` still equals the removed volume path inside the user's mount, or parent replacement while the relevant path-like `ENV` is pinned. |
| 4 | `USER_UID_CHANGED` | **CRITICAL** (bind) / **HIGH** (volume) / **MEDIUM** (named) | `Config.User` changes and `!HasExplicitUser`. `CRITICAL` with bind mounts; `HIGH` with named volumes only. Downgrade to `MEDIUM` with explanation if either side is a non-numeric username (`postgres` vs `999`, since `/etc/passwd` lives in layers). |
| 5 | `ENTRYPOINT_CHANGED` | **HIGH** / **INFO** | `Entrypoint` changes: `HIGH` if `HasExplicitCommand && !HasExplicitEntrypoint` (user args now feed a different binary). Drops to `INFO` if `HasExplicitEntrypoint` (Compose `entrypoint:` overrides image entrypoint and clears image `CMD`). |
| 6 | `ENV_DEFAULT_CHANGED` | **HIGH** / **MEDIUM** / **INFO** | Non-ignored `ENV` default changes, key not in `ContainerEnvKeys`, and Rule 2 didn't fire. Path-like vars: **`HIGH` only if old/new path overlaps a user mount (`isWithinMount`) or appears in `CommandArgs`** (downgraded to **`INFO`** when both old and new paths stay inside the same mount during a stateful DB major upgrade), otherwise **`INFO`** (keeps `JAVA_HOME` / `PYTHONHOME` bumps quiet). Non-path config vars: **`MEDIUM`**. |
| 7 | `ENV_DEFAULT_REMOVED` | **MEDIUM** | Non-ignored `ENV` key present in `oldSnap` is removed in `newSnap`, and key is not in `ContainerEnvKeys`. |
| 8 | `EXPOSED_PORT_CHANGED` | **MEDIUM** | Port mapped in `MappedContainerPorts` **was present in `oldSnap.ExposedPorts`** and is **absent in `newSnap.ExposedPorts`**. *(Skipped if `oldSnap` never declared `EXPOSE`.)* Wording: *"image no longer declares port X (likely port change)"*. |
| 9 | `HEALTHCHECK_CHANGED` | **HIGH** (removed) / **MEDIUM** (changed) | `Config.Healthcheck` removed or modified while `len(HealthDependents) > 0` (`depends_on: condition: service_healthy`). |
| 10 | `WORKDIR_CHANGED` | **MEDIUM** | `WorkingDir` changes, `!HasExplicitWorkdir`, and `CommandArgs` contains a relative path (`./...` or relative token). *(Never checks bind mount sources.)* |
| 11 | `CMD_CHANGED` | **MEDIUM** / **INFO** | `Cmd` changes and `!HasExplicitCommand && !HasExplicitEntrypoint`. `MEDIUM` if `Entrypoint` is empty; `INFO` otherwise. |
| 12 | `STOPSIGNAL_CHANGED` | **INFO** | `StopSignal` changes (normalizing empty string as `SIGTERM`). |
| 13 | `MAJOR_VERSION_BUMP` | **HIGH** (mounted stateful DB) / **INFO** (other) | On strict semver major increase on the same normalized repo (`17-alpine` → `18-alpine`, with label/env fallback for floating tags like `mariadb:lts`; **skips CalVer** like `2025.12` or `24.04.1`), emit `HIGH` for mounted stateful DB allowlist (`postgres`, `mysql`, `mariadb`, `mongo`, `redis`, `valkey`, `elasticsearch`, `opensearch`) and `INFO` otherwise (including unmounted ephemeral DB/cache services). |
| 14 | `IMAGE_REPO_CHANGED` | **MEDIUM** | Normalized registry/repository identity changed (`mysql` → `mariadb`, `redis` → `valkey`, or cross-registry move); skips semver major comparison. |
| 15 | `UNPINNED_TAG` | **INFO** | Target or current ref uses `:latest` or omits a tag/digest (*"unpinned tag; results reflect remote state at time of run"*). |
| 16 | `RELEASE_NOTES_ADVISORY` | **MEDIUM** / **INFO** *(advisory)* | Upstream GitHub Releases notes (v0.2) contain breaking/migration keywords (`INFO`) and/or mention configured Compose env keys, mount targets, or command flags (`MEDIUM` when combined with breaking keywords). |

**Mandatory Footer (All Output Formats):**
> *Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal). Not checked: application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes.*

---

## 6. Repository Layout

```text
dockflight/
├── cmd/dockflight/main.go
├── internal/
│   ├── cli/        root.go  check.go  diff.go  git.go
│   ├── compose/    loader.go  loader_test.go
│   ├── oci/        client.go  cache.go  platform.go  client_test.go   # tested via pkg/registry
│   ├── diff/       types.go  engine.go  rules.go  path.go  semver.go  ignore.go  engine_test.go
│   ├── output/     table.go  json.go  markdown.go  golden_test.go
│   └── releases/   github.go                                          # v0.2
├── docs/rules/     DATA_PATH_OUTSIDE_MOUNT.md  ...                    # linked from findings
├── testdata/
│   ├── configs/    postgres17.json  postgres18.json  openjdk17.json  openjdk21.json  ...
│   ├── compose/    pg-upgrade.yml  pg-upgrade-fixed.yml  uid-shift.yml  port-change.yml  noop.yml
│   └── golden/     *.txt  *.json  *.md
├── .github/workflows/ci.yml       # go vet, go test, cached-speed benchmark on linux + windows
├── .goreleaser.yaml               # v0.3
├── go.mod
└── README.md
```

---

## 7. Phased Milestones & Quality Bar

### Quality Bar (Enforced From Day One)
1. **False-positive budget:** Corpus test (recent patch/minor tags of popular images × sample Compose files). Any rule firing on > ~5% of patch bumps gets tightened or downgraded.
2. **Self-explaining findings:** Every finding outputs `RuleID`, `old → new` evidence, colliding Compose field, actionable fix suggestion, and `docs/rules/<RULE_ID>.md` link.
3. **Cached benchmark in CI:** Benchmark rule evaluation + warm-cache lookup in CI (`go test -bench=.`) to catch algorithmic regressions cleanly.

### Milestone 1 — `v0.1.0` (~1 Week: Core Registry-Only CLI)
1. **Scaffold & Live Fixture Capture:** Initialize `go.mod`, Cobra CLI, and `internal/oci/` (shared `remote.Puller`, `singleflight`, HEAD-with-`405`-fallback, platform resolution, atomic digest cache, `404`/`401`/`429` handling, `pkg/registry` tests). Fetch and save real configs (`postgres:17`, `postgres:18`, `openjdk:17`, `openjdk:21`, `traefik:v2.11`, `traefik:v3.3`, `alpine:3.19`, `alpine:3.20`) into `testdata/configs/` **and inspect exact JSON fields before coding rules**.
2. **Compose Loader (`internal/compose/`):** `compose-go/v2` loader producing `ServiceSpec` (`environment:`/`env_file:` keys only, skip `build:`-only services, tolerate missing `.env`), plus `--base-file` and `--git-base <ref>` pair resolver (evaluating against **new** `ServiceSpec` and skipping newly added services).
3. **Rule Engine (`internal/diff/`):** Implement rules 1–14, POSIX `isWithinMount`, root-cause grouping, remediation hints, and `spec == nil` mode.
   - **Required M1 unit tests:**
     - `pg17→18` on old mount produces grouped `DATA_PATH_OUTSIDE_MOUNT` (`CRITICAL`) + `MAJOR_VERSION_BUMP` (`HIGH`).
     - `pg17→18` when `new.yml` already updated mount to `/var/lib/postgresql` (or overrode `PGDATA` in `environment:`) → **no** `CRITICAL` finding (only `MAJOR_VERSION_BUMP` `HIGH`).
     - Sibling path boundary test (`/var/lib/postgresql-backup` does **not** match mount `/var/lib/postgresql`) + Windows host POSIX slash test.
     - **No-op update (same image/config) produces zero findings.**
     - `openjdk:17→21` `JAVA_HOME` change with no overlapping mount/`command:` produces `INFO` (not `HIGH`).
     - Numeric UID shift with bind mount (`CRITICAL`), named volume (`HIGH`), and named user (`MEDIUM`).
     - Entrypoint change with `command:` set (`HIGH`), and dropped to `INFO` when `entrypoint:` is also set.
     - Mapped port removed from `EXPOSE` (`MEDIUM`), and skipped when old image never declared `EXPOSE`.
     - Healthcheck removed with `service_healthy` dependent (`HIGH`).
     - Single-platform OS/arch mismatch & dropped multi-arch platform (`CRITICAL`).
     - CalVer (`2025.12→2026.01`) skipped by `MAJOR_VERSION_BUMP`; cross-repo swap (`mysql:8→mariadb:11`) emits `IMAGE_REPO_CHANGED` instead of semver bump.
     - **Secret-leak test:** sentinel secret value in `.env` / `environment:` never appears in `table`, `json`, or `markdown` output.
4. **Output & CLI (`internal/output/`, `internal/cli/`):** `table`, `json`, `markdown` formatters + mandatory footer + golden tests + exit codes `0–3`.

### Milestone 2 — `v0.2.0` (Week 2: Action & Release Notes → **Public Launch**)
- **Official GitHub Action (`action.yml`):** Automatically fetches the PR base SHA (`git fetch --no-tags --depth=1 origin ${{ github.event.pull_request.base.sha }}` so default shallow clones work out-of-the-box!), runs `dockflight check --git-base <base_sha> --format markdown`, and posts/updates one sticky PR comment.
- **Advisory Release-Notes Scanner (`internal/releases/`):** Resolves `org.opencontainers.image.source` (silent skip if absent + embedded repo map for official images publishing GitHub Releases such as `redis`, `valkey`, `traefik`, `caddy`, `grafana`, `immich`; upstream `postgres/postgres` publishes no GitHub Releases), fetches GitHub Releases (with direct `/releases/tags/<tag>` fallback and `GITHUB_TOKEN` support), flags breaking/migration keywords + mentions of configured `ContainerEnvKeys`, mount paths, and `command:` flags. Strictly advisory (`INFO`/`MEDIUM`, never `CRITICAL`).

### Milestone 3 — `v0.3.0` (Week 3: Lockfile, Daemon & Packaging)
- `dockflight lock` + plain `dockflight check` against `dockflight.lock` (catches floating `:latest` rebuilds).
- `dockflight check --latest` suffix-preserving semver tag discovery.
- Optional local daemon inspection behind a tiny interface (`docker`/`podman image inspect` or `github.com/moby/moby/client` with API negotiation, tested via `httptest.Server`).
- GoReleaser: Linux/macOS/Windows binaries, Homebrew formula, Scoop bucket, and `ghcr.io` container image.

### Milestone 4 — `v0.4.0` (Week 4: Homelab Scale & Knowledge Base)
- `dockflight check --recursive <dir>` for multi-folder homelabs (Dockge, Komodo, Portainer).
- Community **Known-Breaks Knowledge Base (`rules/*.yaml`)** embedded in binary, seeded with 10 real app-level breaks metadata can't see (Traefik v2→v3, Nextcloud major skips, Immich, Paperless-ngx, Authentik).
- Base-OS / libc shift detection (`alpine` ↔ `debian` / `distroless` labels) + `.dockflight.yml` ignore file + **SARIF** output for GitHub code scanning.

---

## 8. Launch Playbook (Execute After v0.2 Ships)

- **Hero asset:** 15-second `vhs` terminal GIF of `dockflight check --target db=postgres:18` catching the Postgres 18 mount break in `< 0.5s` with zero layer pulls—showing both the remediation hint and the honest footer.
- **Channels:** `r/selfhosted` & `r/docker` (angle: pre-flight safety before manual `docker compose pull`), Hacker News **Show HN** (angle: Compose-aware OCI config diff via ~5 KB JSON without pulling layers), **selfh.st Weekly**, **Console.dev**, **DevOps Weekly**, `awesome-selfhosted`, `awesome-docker`.
- **Growth loop:** Unobtrusive *"Checked by dockflight"* footer on GitHub Action PR comments, plus sharing real findings in community upgrade threads when popular images ship major updates.

---

## 9. Fact-Check Ledger (All Verified)

- [x] **Postgres 18 entrypoint behavior:** Official Postgres 18 image changed `VOLUME` to `/var/lib/postgresql` and `PGDATA` to `/var/lib/postgresql/18/docker`, and **actively refuses to start** when it detects an old `/var/lib/postgresql/data` mount. *(Still inspect raw JSON strings on Day 1 fixture capture.)*
- [x] **Docker v29 Go SDK deprecation:** `github.com/docker/docker` is deprecated after `v28.5.2+incompatible`; supported modules are `github.com/moby/moby/client` and `github.com/moby/moby/api`.
- [x] **Watchtower archival date:** `containrrr/watchtower` was archived read-only on **December 17, 2025**.
- [x] **Docker Hub rate limits:** Anonymous = **100 pulls / 6h per IP** (IPv4 or IPv6 `/64`); authenticated Docker Personal = **200 pulls / 6h**; `HEAD` manifest checks do not consume pull quota (Docker cancelled the proposed 10/hr drop in early 2025).
- [x] **`dockflight` name availability:** Verified zero matches across GitHub repositories, `pkg.go.dev`, `npmjs.com`, and Homebrew (`formulae.brew.sh`). *(Re-check right before creating public repo.)*

---

## 10. Open Owner Decisions

1. **GitHub owner/org** for `go mod init github.com/<owner>/dockflight`.
2. **Scope of `check`:** Default to checking **only** services specified by `--target` (or changed in `--base-file` / `--git-base`) in v0.1. *(Recommended: yes.)*
3. **Unpinned `:latest` behavior:** Emit `UNPINNED_TAG` (`INFO`) rather than failing under `--strict`. *(Recommended: yes.)*

---

## 11. Long-Term Roadmap (Post-v0.4 / v1.0+)

1. **Webhook / Notifier Integration (`dockflight serve`):** Let `DIUN`, `What's Up Docker`, or `dockcheck` call `dockflight` when a new tag appears so their Discord/ntfy/Gotify alerts automatically include contract-collision warnings.
2. **End-of-Life Awareness:** Query `endoflife.date` API to surface `INFO`/`MEDIUM` EOL notices (e.g., *"postgres 13 is EOL"*), making `dockflight` useful even between upgrades.
3. **`--fix` YAML Patch Preview:** Print a unified diff patch for Compose fixes (never mutating files silently in place).
4. **Opt-in `--deep` Layer Check (Post-1.0):** Stream only targeted layer tar headers to verify whether binaries referenced in user `command:` / `CMD-SHELL` healthchecks (`sh`, `bash`, `curl`, `wget`) still exist in the new image.
5. **`dockflight trial` Sandbox (Post-1.0, Daemon Required):** Clone volumes to temporary snapshots, boot the target image with the user's Compose config, verify healthcheck/logs, and tear down cleanly.
6. **Supply-Chain Diff:** Warn if cosign signatures, SBOMs, or provenance attestations disappear between versions, or if `org.opencontainers.image.source` changes repository owner.
7. **Public Breaking-Changes Index & K8s/Helm Support:** Weekly automated runs against the top ~200 self-hosted images published as a static site + RSS feed (doubling as a false-positive regression corpus), followed by Kubernetes Deployment / Helm `values.yaml` input adapters.
