# dockflight

**Compose-aware OCI image-contract diff, run before you update.**

`dockflight` catches image-contract changes that collide with your Compose setup before you pull: data paths (`PGDATA`), container UIDs, dropped platforms, `ENTRYPOINT`/`CMD` shifts, exposed ports, `ENV` defaults, `WORKDIR`, and `HEALTHCHECK` removals — without pulling image layers or running a Docker daemon.

![dockflight catching Postgres 18 PGDATA mount break](docs/assets/demo.gif)

> **Scope notice:**
> **Checked:** OCI image contract (`platform`, `env`, `user`, `entrypoint`/`cmd`, `ports`, `volumes`, `workdir`, `healthcheck`, `stopsignal`).
> **Not checked:** application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes.

---

## Why `dockflight`? (Honest Positioning)

Most update tools tell you *that* a newer tag exists, pull it blindly, or show raw image diffs without reading your `compose.yaml`. `dockflight` cross-references the new image's OCI contract against your actual Compose mounts, env keys, ports, `command:`, `user:`, and `depends_on` healthchecks.

| Tool / Category | What it does | What it misses compared to `dockflight` |
|---|---|---|
| **Update notifiers** (`DIUN`, `What's Up Docker`, `dockcheck`) | Alert you when a newer image tag or digest is pushed | Do not inspect what changed inside the image contract or whether it collides with your Compose file |
| **Auto-updaters** (`Watchtower` forks, `Freshdock`) | Pull and recreate containers automatically, or roll back after a failed healthcheck | Act *after* pulling — too late if an entrypoint or migration already touched persistent data |
| **GitOps bots** (`Renovate`, `Dependabot`) | Open image-bump PRs and link generic upstream release notes | Blind to your local mounts, port mappings, `user:`, `command:`, and env overrides |
| **Raw image differs** (`diffoci`, `crane config \| diff`) | Diff two OCI images or configs | Know nothing about your `compose.yaml`, so benign `ENV` churn and breaking mount shifts look identical |
| **Static validators** (`docker compose config`) | Validate Compose YAML syntax and interpolation | Inspect only your current Compose file, not the incoming OCI image manifest or config |
| **`dockflight`** | Diffs OCI image metadata contracts against your Compose setup (plus advisory GitHub release-notes checks) | **Not checked:** app config syntax, on-disk database format migrations, or scripts inside image layers |

---

## GitHub Action (Renovate / Dependabot PRs)

Drop this 8-line workflow into `.github/workflows/dockflight.yml` to check every Compose image-bump PR and post/update a single sticky PR comment:

```yaml
on: [pull_request]
permissions: { contents: read, pull-requests: write }
jobs:
  dockflight:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: faizaanp/dockflight@v0.2.0
```

- Automatically fetches the PR base commit for shallow clones (`actions/checkout@v4` default) and skips cleanly when no base SHA exists (e.g., `workflow_dispatch` or new-branch pushes).
- Evaluates collisions against the **new** Compose file, so PRs that update mounts or env vars alongside an image bump clear `CRITICAL` mount/env collisions (stateful database major upgrades still flag `MAJOR_VERSION_BUMP` `HIGH` as a dump/restore reminder).
- Optional inputs: `file` (default auto-discover), `platform` (default `linux/amd64`), `strict` (default `false`), `comment-on-pr` (default `true`; degrades gracefully on read-only fork/Dependabot tokens), `no-releases` (default `false`), `github-token` (default `${{ github.token }}`).

---

## Install & Build

Requires Go 1.26.11+.

```bash
# Install directly
go install github.com/faizaanp/dockflight/cmd/dockflight@latest

# Or build from source
git clone https://github.com/faizaanp/dockflight.git
cd dockflight
go build -o dockflight ./cmd/dockflight
```

On Windows PowerShell:

```powershell
go build -o dockflight.exe ./cmd/dockflight
```

---

## Quick Start

### 1. Check a Compose update with `--target`

```bash
# Auto-discovers compose.yaml / docker-compose.yml in the current directory:
dockflight check --target db=postgres:18
# Or pass an explicit Compose file (e.g. from this repo root):
dockflight check -f testdata/compose/pg-upgrade.yml --target db=:18
```

Example output (catching the Postgres 17 → 18 `PGDATA` mount collision in `testdata/compose/pg-upgrade.yml`):

```text
Scanning pg-upgrade.yml (1 targeted service(s), platform: linux/amd64)...

  SERVICE  CURRENT               TARGET                STATUS
  db       postgres:17 (remote)  postgres:18 (remote)  ✗ 1 CRITICAL, 1 HIGH

─────────────────────────────────────────────────────────────────────
✗ [CRITICAL] db (postgres:17 -> postgres:18) — DATA_PATH_OUTSIDE_MOUNT
  • Env default PGDATA changed: /var/lib/postgresql/data -> /var/lib/postgresql/18/docker
  • Declared VOLUME changed: /var/lib/postgresql/data -> /var/lib/postgresql
  • Collides with pg-upgrade.yml mounts `/var/lib/postgresql/data`
  → Impact: Postgres 18+ entrypoint refuses to start when an old /var/lib/postgresql/data mount is present.
  → Fix: Back up first (`pg_dumpall`), then mount `/var/lib/postgresql` (or pin `PGDATA=/var/lib/postgresql/data` during transition).
  → Docs: https://github.com/faizaanp/dockflight/blob/main/docs/rules/DATA_PATH_OUTSIDE_MOUNT.md

! [HIGH] db (postgres:17 -> postgres:18) — MAJOR_VERSION_BUMP
  • Image major version jumped: 17 -> 18
  → Impact: Stateful database major upgrade (17 -> 18) typically requires logical dump/restore or offline upgrade tooling.
  → Fix: Back up persistent volumes and check upstream major-upgrade notes.
  → Docs: https://github.com/faizaanp/dockflight/blob/main/docs/rules/MAJOR_VERSION_BUMP.md

Checked: OCI image contract (platform, env, user, entrypoint/cmd, ports, volumes, workdir, healthcheck, stopsignal).
Not checked: application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes.
Exit code: 2
```

### 2. Compare two Compose files (`--base-file`) or a Git ref (`--git-base`)

Evaluates rules against the **new** Compose configuration so PRs that already update mounts/env alongside an image bump clear `CRITICAL` collisions (stateful database major upgrades still report `MAJOR_VERSION_BUMP` `HIGH`):

```bash
# Compare against an older Compose file
dockflight check --base-file compose.old.yaml -f compose.yaml

# Compare against a Git ref (e.g., origin/main)
dockflight check --git-base origin/main
```

### 3. Standalone OCI diff (no Compose file required)

```bash
dockflight diff alpine:3.19 alpine:3.20
```

---

## CLI Reference

### Commands

| Command | Purpose |
|---|---|
| `dockflight diff <imageA> <imageB>` | Raw OCI image-contract diff between two image references (`ServiceSpec` omitted). |
| `dockflight check` | Compose-aware check. Requires `--target`, `--base-file`, or `--git-base` (`dockflight.lock` / daemon support planned for v0.3). |

### Flags

| Flag | Default | Description |
|---|---|---|
| `--format` | `table` | Output format: `table`, `json`, or `markdown` |
| `--platform` | `linux/<GOARCH>` | Target container platform (e.g. `linux/amd64`, `linux/arm64`) |
| `--strict` | `false` | Escalate `MEDIUM` findings to exit code `1` |
| `--no-cache` | `false` | Bypass local content-addressed digest/config cache |
| `--no-releases` | `false` | Skip advisory GitHub release-notes lookup (`RELEASE_NOTES_ADVISORY`) |
| `--concurrency` | `4` | Max concurrent registry checks |
| `--timeout` | `60s` | Overall command timeout (`0` disables) |
| `--version` | — | Print `dockflight` version and exit |
| `-f, --file` | auto-discovered | Compose file path(s) (`compose.yaml`, `compose.yml`, `docker-compose.yml`, `docker-compose.yaml`) |
| `--target` | — | Target update `svc=image[:tag]` or `svc=:tag` (repeatable) |
| `--base-file` | — | Previous Compose file to diff against |
| `--git-base` | — | Git ref to load baseline Compose file(s) from |
| `--env-file` | `.env` | Alternate project `.env` file for Compose interpolation |

### Exit Codes

| Code | Meaning |
|---|---|
| `0` | Zero findings, or highest severity is `INFO`, or `MEDIUM` without `--strict` |
| `1` | Highest severity is `HIGH`, or `MEDIUM` with `--strict` |
| `2` | At least one `CRITICAL` finding |
| `3` | CLI flag error, YAML/git parse error, missing image (`404`), auth failure (`401`/`403`), or rate limit (`429`) |

---

## Rules Reference

All 16 rules are documented under [`docs/rules/`](docs/rules/):

| # | Rule ID | Severity | What it catches |
|---|---|---|---|
| 1 | [`PLATFORM_DROPPED`](docs/rules/PLATFORM_DROPPED.md) | `CRITICAL` | Target `--platform` missing from multi-arch index or mismatched on single-platform manifest |
| 2 | [`DATA_PATH_OUTSIDE_MOUNT`](docs/rules/DATA_PATH_OUTSIDE_MOUNT.md) | `CRITICAL` | Path-like `ENV` default shifts outside all Compose mounts (groups correlated `VOLUME` changes) |
| 3 | [`VOLUME_PATH_CHANGED`](docs/rules/VOLUME_PATH_CHANGED.md) | `HIGH` / `MEDIUM` / `INFO` | Mounted `VOLUME` removed (`HIGH`), new unmounted `VOLUME` added (`MEDIUM`), or metadata-only drop with unchanged `WORKDIR` / pinned env (`INFO`) |
| 4 | [`USER_UID_CHANGED`](docs/rules/USER_UID_CHANGED.md) | `CRITICAL` / `HIGH` / `MEDIUM` | Container `USER` changed without Compose `user:` (`CRITICAL` bind mount, `HIGH` named volume, `MEDIUM` non-numeric user) |
| 5 | [`ENTRYPOINT_CHANGED`](docs/rules/ENTRYPOINT_CHANGED.md) | `HIGH` / `INFO` (`MEDIUM` in `diff`) | `ENTRYPOINT` changed (`HIGH` when Compose sets `command:` without `entrypoint:`) |
| 6 | [`ENV_DEFAULT_CHANGED`](docs/rules/ENV_DEFAULT_CHANGED.md) | `HIGH` / `MEDIUM` / `INFO` | Non-ignored `ENV` default changed without Compose override (`HIGH` if path hits mount/`command:`, `MEDIUM` config var, `INFO` unmounted runtime path) |
| 7 | [`ENV_DEFAULT_REMOVED`](docs/rules/ENV_DEFAULT_REMOVED.md) | `MEDIUM` | Non-ignored `ENV` default removed when not set in Compose `environment:` or `env_file:` |
| 8 | [`EXPOSED_PORT_CHANGED`](docs/rules/EXPOSED_PORT_CHANGED.md) | `MEDIUM` | Compose-mapped port was `EXPOSE`d in the current image and is absent in the target image |
| 9 | [`HEALTHCHECK_CHANGED`](docs/rules/HEALTHCHECK_CHANGED.md) | `HIGH` / `MEDIUM` (`INFO` in `diff`) | `HEALTHCHECK` removed (`HIGH`) or changed (`MEDIUM`) while another service uses `depends_on: condition: service_healthy` |
| 10 | [`WORKDIR_CHANGED`](docs/rules/WORKDIR_CHANGED.md) | `MEDIUM` (`INFO` in `diff`) | `WORKDIR` changed without Compose `working_dir:` while `command:` uses a relative path |
| 11 | [`CMD_CHANGED`](docs/rules/CMD_CHANGED.md) | `MEDIUM` / `INFO` | `CMD` changed without Compose `command:`/`entrypoint:` (`MEDIUM` when image has no `ENTRYPOINT`) |
| 12 | [`STOPSIGNAL_CHANGED`](docs/rules/STOPSIGNAL_CHANGED.md) | `INFO` | `STOPSIGNAL` changed (treating empty as `SIGTERM`) |
| 13 | [`MAJOR_VERSION_BUMP`](docs/rules/MAJOR_VERSION_BUMP.md) | `HIGH` / `INFO` | Semver major version jump on same repo (`HIGH` for stateful databases; `INFO` otherwise; skips CalVer) |
| 14 | [`IMAGE_REPO_CHANGED`](docs/rules/IMAGE_REPO_CHANGED.md) | `MEDIUM` | Normalized image repository changed (e.g., `mysql` → `mariadb`) |
| 15 | [`UNPINNED_TAG`](docs/rules/UNPINNED_TAG.md) | `INFO` | Current or target ref uses `:latest` or omits a tag/digest (never fails, even with `--strict`) |
| 16 | [`RELEASE_NOTES_ADVISORY`](docs/rules/RELEASE_NOTES_ADVISORY.md) | `MEDIUM` / `INFO` *(advisory-only)* | Upstream GitHub release notes mention breaking keywords and/or your configured env keys or mounts (`GITHUB_TOKEN`-aware; gracefully skips if unavailable; disable with `--no-releases`) |

---

## License

MIT
