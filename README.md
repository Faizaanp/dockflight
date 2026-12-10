# dockflight

**Pre-flight OCI image-contract checks for Docker Compose.**

Before you run `docker compose pull`, `dockflight` inspects the incoming image's OCI metadata (~5 KB of JSON — **no layer pulls, no Docker daemon**) and cross-references it against your `compose.yaml` to catch breaking changes: shifted data paths (like Postgres 18's `PGDATA` change), container UID changes, dropped CPU architectures, `ENTRYPOINT`/`CMD` shifts, removed `EXPOSE`d ports, `ENV` default changes, `WORKDIR` changes, and `HEALTHCHECK` removals.

![dockflight catching Postgres 18 PGDATA mount break](docs/assets/demo.gif)

> **What `dockflight` checks — and what it doesn't:**  
> **Checked:** OCI image contract (`platform`, `env`, `user`, `entrypoint`/`cmd`, `ports`, `volumes`, `workdir`, `healthcheck`, `stopsignal`) plus optional advisory GitHub release-notes checks.  
> **Not checked:** application config syntax, database on-disk format migrations, or scripts inside image layers. Always read upstream release notes before major upgrades.

---

## Install

Requires Go (`go install` automatically uses the toolchain declared in `go.mod`).

```bash
go install github.com/faizaanp/dockflight/cmd/dockflight@latest
```

Or build from source:

```bash
git clone https://github.com/faizaanp/dockflight.git
cd dockflight
go build -o dockflight ./cmd/dockflight        # Linux / macOS
# go build -o dockflight.exe ./cmd/dockflight  # Windows PowerShell
```

---

## Quick Start

### 1. Check a planned image update against your Compose file

Run inside any directory containing `compose.yaml` or `docker-compose.yml`:

```bash
# Check upgrading the "db" service to postgres:18
dockflight check --target db=postgres:18

# Shorthand when only the tag changes
dockflight check --target db=:18

# Check multiple services at once
dockflight check --target db=:18 --target cache=:8-alpine
```

Example output catching the Postgres 17 → 18 `PGDATA` mount collision:

```text
Scanning compose.yaml (1 service(s), platform: linux/amd64)...

  SERVICE  CURRENT               TARGET                STATUS
  db       postgres:17 (remote)  postgres:18 (remote)  ✗ 1 CRITICAL, 1 HIGH

─────────────────────────────────────────────────────────────────────
✗ [CRITICAL] db (postgres:17 -> postgres:18) — DATA_PATH_OUTSIDE_MOUNT
  • Env default PGDATA changed: /var/lib/postgresql/data -> /var/lib/postgresql/18/docker
  • Declared VOLUME changed: /var/lib/postgresql/data -> /var/lib/postgresql
  • Collides with compose.yaml mounts `/var/lib/postgresql/data`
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

### 2. Diff a branch or Compose file change (`--git-base` / `--base-file`)

Great for reviewing Renovate/Dependabot PRs or local branch edits. Rules evaluate against your **new** Compose configuration, so updating a mount or env override in the same change clears the collision:

```bash
# Compare current Compose file against origin/main
dockflight check --git-base origin/main

# Compare against an older Compose file on disk
dockflight check --base-file compose.old.yaml -f compose.yaml
```

### 3. Diff any two images without a Compose file

```bash
dockflight diff postgres:17 postgres:18
dockflight diff --platform linux/arm64 traefik:v2.11 traefik:v3.2
```

### 4. Machine-readable output (`json` / `markdown`)

```bash
# Pipe structured findings to jq
dockflight check --git-base origin/main --format json | jq '.services[].findings[] | select(.severity == "CRITICAL")'

# Generate a Markdown report for PR comments or tickets
dockflight check --git-base origin/main --format markdown
```

---

## GitHub Action (Renovate / Dependabot PRs)

Add `.github/workflows/dockflight.yml` to automatically check Compose image-bump PRs and maintain a single sticky PR comment:

```yaml
on: [pull_request]
permissions:
  contents: read
  pull-requests: write

jobs:
  dockflight:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: faizaanp/dockflight@v0.2.0
```

- Handles shallow clones (`actions/checkout@v4` default) automatically by fetching the PR base SHA.
- Evaluates against the **new** Compose file, so PRs that fix mounts/env overrides alongside the image bump clear `CRITICAL` collisions.
- Degrades gracefully on read-only fork or Dependabot tokens if `pull-requests: write` is unavailable.
- **Inputs:** `file` (auto-discovered by default), `platform` (`linux/amd64`), `strict` (`false`), `comment-on-pr` (`true`), `no-releases` (`false`), `timeout` (`60s`), `github-token` (`${{ github.token }}`).
- **Outputs:** `exit-code` (`0`, `1`, `2`, or `3`), `has-report` (`true` or `false`).

---

## How It Works

- **No layer pulls & no Docker daemon:** Talks directly to OCI registries (Docker Hub, GHCR, Quay, private registries via your existing `docker login` credentials) and downloads only the manifest and config JSON (~5 KB per image).
- **Rate-limit friendly:** Uses `HEAD` manifest lookups first (which do not consume Docker Hub pull quota) and caches immutable digest-to-config mappings locally. Tag-to-digest mappings are never cached across runs. Table output tags each ref with its metadata source: `(remote)`, `(cache)`, or `(daemon)`.
- **Secret-safe by design:** Reads `.env` and `env_file:` only for Compose interpolation and variable *names*. Environment values are discarded immediately and never stored in memory, printed in reports, or sent to external APIs.
- **Cross-platform:** Runs on Linux, macOS, and Windows while always targeting `linux/<arch>` container images by default (override with `--platform`).

---

## How `dockflight` Compares

| Tool / Category | What it does | How `dockflight` complements it |
|---|---|---|
| **Update notifiers** (`DIUN`, `What's Up Docker`, `dockcheck`) | Alert you when a newer tag or digest is pushed | `dockflight` checks whether that new image's contract collides with your Compose mounts, env, ports, and commands |
| **Auto-updaters** (`Watchtower` forks, `Freshdock`) | Pull and recreate containers automatically | `dockflight` runs *before* pulling, before an entrypoint or migration can touch persistent volumes |
| **GitOps bots** (`Renovate`, `Dependabot`) | Open image-bump PRs with upstream links | `dockflight` runs in CI on those PRs and flags collisions specific to your `compose.yaml` |
| **Raw image differs** (`diffoci`, `crane config \| diff`) | Show raw differences between two OCI configs | `dockflight` filters build-metadata churn and scores changes against your actual Compose config |
| **Static validators** (`docker compose config`) | Validate Compose YAML syntax and interpolation | `dockflight` inspects the incoming remote image manifest and config |

---

## CLI Reference

### Commands

| Command | Purpose |
|---|---|
| `dockflight check` | Compose-aware contract check. Requires `--target`, `--base-file`, or `--git-base`. |
| `dockflight diff <imageA> <imageB>` | Standalone OCI image-contract diff between any two image references. |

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

## Contributing & Feedback

Found a false positive on a popular image, or an image-contract break `dockflight` should catch? Open an issue with the image tags (`old -> new`) and a sanitized snippet of your `compose.yaml`.

To run the offline test suite locally:

```bash
go test ./...
```

---

## License

MIT
