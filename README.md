# dockflight

**Pre-flight OCI image-contract checks for Docker Compose.**

Before you run `docker compose pull`, `dockflight` inspects the incoming image's OCI metadata (~5 KB of JSON — **no layer pulls, no Docker daemon required**) and cross-references it against your `compose.yaml` to catch breaking changes: shifted data paths (like Postgres 18's `PGDATA` change), container UID changes, dropped CPU architectures, `ENTRYPOINT`/`CMD` shifts, removed `EXPOSE`d ports, `ENV` default changes, `WORKDIR` changes, `HEALTHCHECK` removals, `BASE_OS_SHIFT` (glibc ↔ musl ↔ distroless), and curated Known-Breaks application upgrade rules.

![dockflight catching Postgres 18 PGDATA mount break](docs/assets/demo.gif)

> **What `dockflight` checks — and what it doesn't:**  
> **Checked:** OCI image contract (`platform`, `env`, `user`, `entrypoint`/`cmd`, `ports`, `volumes`, `workdir`, `healthcheck`, `stopsignal`), embedded Known-Breaks app rules, and optional advisory GitHub release-notes checks.  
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

### 2. Lockfile, `--latest`, Daemon, and Multi-Stack `--recursive` Workflows

```bash
# Pin current image digests to dockflight.lock
dockflight lock

# Later, check your Compose file against pinned digests in dockflight.lock
dockflight check

# Discover and check against the newest flavor-compatible semver tag in registry
dockflight check --latest

# Compare locally pulled images in Docker/Podman against remote registry
dockflight check --daemon
dockflight check --daemon --daemon-bin podman

# Recursively scan a homelab directory of Compose stacks
dockflight check --recursive ./stacks
dockflight check --recursive ./stacks --latest
```

### 3. Diff a branch or Compose file change (`--git-base` / `--base-file`)

Great for reviewing Renovate/Dependabot PRs or local branch edits. Rules evaluate against your **new** Compose configuration, so updating a mount or env override in the same change clears the collision:

```bash
# Compare current Compose file against origin/main
dockflight check --git-base origin/main

# Compare against an older Compose file on disk
dockflight check --base-file compose.old.yaml -f compose.yaml
```

### 4. Diff any two images without a Compose file

```bash
dockflight diff postgres:17 postgres:18
dockflight diff --platform linux/arm64 traefik:v2.11 traefik:v3.2
```

### 5. Machine-readable output (`json` / `markdown` / `sarif`)

```bash
# Pipe structured findings to jq
dockflight check --git-base origin/main --format json | jq '.services[].findings[] | select(.severity == "CRITICAL")'

# Generate a Markdown report for PR comments or tickets
dockflight check --git-base origin/main --format markdown

# Generate SARIF v2.1.0 for GitHub Code Scanning
dockflight check --git-base origin/main --format sarif > dockflight.sarif
```

---

## Rule Suppressions (`.dockflight.yml`)

Create a `.dockflight.yml` next to your Compose file (or at the `--recursive` root) to suppress acknowledged findings:

```yaml
ignore:
  - service: legacy-app
    rule: ENV_DEFAULT_CHANGED
    reason: "handled by wrapper script"
    expires: "2027-06-01"
  - rule: UNPINNED_TAG
```

**Trust & safety guardrails:**
- Every entry **must** specify a valid `rule` ID (bare `service:`-only wildcards and unknown YAML keys are rejected).
- `CRITICAL` findings **cannot** be suppressed unless `--allow-ignore-critical` is explicitly passed.
- In `--git-base` mode, `.dockflight.yml` is loaded from the **base ref** (never the PR head) so a PR cannot silently suppress its own findings.
- Every report footer and JSON output lists the exact rule ID, service, and severity of all suppressed findings.

---

## GitHub Action (Renovate / Dependabot PRs)

Add `.github/workflows/dockflight.yml` to automatically check Compose image-bump PRs and maintain a single sticky PR comment (or upload SARIF to GitHub Code Scanning):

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
      - uses: faizaanp/dockflight@v0.4.0
```

- Handles shallow clones (`actions/checkout@v4` default) automatically by fetching the PR base SHA.
- On events with no base commit SHA (all-zero SHA on a new branch push), skips cleanly with exit `0` and `has-report=false`.
- Evaluates against the **new** Compose file while loading `.dockflight.yml` from the **base commit**, so PRs that fix mounts/env overrides clear `CRITICAL` collisions while PRs cannot suppress their own findings.
- Degrades gracefully on read-only fork or Dependabot tokens if `pull-requests: write` is unavailable.
- **Inputs:** `file`, `recursive`, `platform` (`linux/amd64`), `format` (`markdown` | `sarif` | `json` | `table`), `strict` (`false`), `allow-ignore-critical` (`false`), `comment-on-pr` (`true`), `no-releases` (`false`), `timeout` (`60s`), `github-token` (`${{ github.token }}`).
- **Outputs:** `exit-code` (`0`, `1`, `2`, or `3`), `has-report` (`true` or `false`), `report-file` (path to generated report, e.g. for `upload-sarif`).

---

## How It Works

- **No layer pulls & no Docker daemon required:** Talks directly to OCI registries (Docker Hub, GHCR, Quay, private registries via your existing `docker login` credentials) and downloads only the manifest and config JSON (~5 KB per image).
- **Rate-limit friendly & tamper-verified cache:** Uses `HEAD` manifest lookups first (zero Docker Hub pull quota) and caches immutable content-addressed manifests/configs verified against their SHA-256 digest chain on every read. Tag-to-digest mappings are never cached across runs.
- **Secret-safe by design:** Reads `.env` and `env_file:` only for Compose interpolation and variable *names*. Environment values are discarded immediately and never stored in memory, printed in reports, or sent to external APIs.
- **Cross-platform:** Runs on Linux, macOS, and Windows while always targeting `linux/<arch>` container images by default (override with `--platform`).

---

## CLI Reference

### Commands

| Command | Purpose |
|---|---|
| `dockflight check` | Compose-aware contract check via `dockflight.lock`, `--target`, `--base-file`, `--git-base`, `--latest`, `--daemon`, or `--recursive`. |
| `dockflight lock` | Pin current Compose service image digests to `dockflight.lock`. |
| `dockflight diff <imageA> <imageB>` | Standalone OCI image-contract diff between any two image references. |

### Flags

| Flag | Default | Description |
|---|---|---|
| `--format` | `table` | Output format: `table`, `json`, `markdown`, or `sarif` |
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
| `--git-base` | — | Git ref to load baseline Compose file(s) and `.dockflight.yml` from |
| `--lockfile` | `<dir>/dockflight.lock` | Explicit path to `dockflight.lock` |
| `--latest` | `false` | Check services against newest flavor-compatible semver tag in registry |
| `--daemon` | `false` | Inspect current local image(s) from Docker/Podman daemon |
| `--daemon-bin` | `docker` | Container CLI binary for `--daemon` (e.g. `docker`, `podman`) |
| `--recursive` | — | Recursively scan directory for Compose stacks |
| `--allow-ignore-critical` | `false` | Allow `.dockflight.yml` to suppress `CRITICAL` findings |
| `--env-file` | `.env` | Alternate project `.env` file for Compose interpolation |

### Exit Codes

| Code | Meaning |
|---|---|
| `0` | Zero findings, or highest severity is `INFO`, or `MEDIUM` without `--strict` |
| `1` | Highest severity is `HIGH`, or `MEDIUM` with `--strict` |
| `2` | At least one `CRITICAL` finding |
| `3` | CLI flag error, YAML/git parse error, failed stack in `--recursive`, missing image (`404`), auth failure (`401`/`403`), or rate limit (`429`) |

---

## Rules Reference

All **27 rules** (17 core/advisory + 10 embedded Known-Breaks KB rules) are documented under [`docs/rules/`](docs/rules/):

### Core & Advisory Rules (17)

| # | Rule ID | Severity | What it catches |
|---|---|---|---|
| 1 | [`PLATFORM_DROPPED`](docs/rules/PLATFORM_DROPPED.md) | `CRITICAL` | Target `--platform` missing from multi-arch index or mismatched on single-platform manifest |
| 2 | [`DATA_PATH_OUTSIDE_MOUNT`](docs/rules/DATA_PATH_OUTSIDE_MOUNT.md) | `CRITICAL` | Path-like `ENV` default shifts outside all Compose mounts (groups correlated `VOLUME` changes) |
| 3 | [`VOLUME_PATH_CHANGED`](docs/rules/VOLUME_PATH_CHANGED.md) | `HIGH` / `MEDIUM` / `INFO` | Mounted `VOLUME` removed (`HIGH`), new unmounted `VOLUME` added (`MEDIUM`), or metadata-only drop with unchanged `WORKDIR` / pinned env (`INFO`) |
| 4 | [`USER_UID_CHANGED`](docs/rules/USER_UID_CHANGED.md) | `CRITICAL` / `HIGH` / `MEDIUM` | Container `USER` changed without Compose `user:` (normalizing `""`/`root`/`0`/`0:0` aliases; `CRITICAL` bind mount, `HIGH` named volume, `MEDIUM` non-numeric user) |
| 5 | [`ENTRYPOINT_CHANGED`](docs/rules/ENTRYPOINT_CHANGED.md) | `HIGH` / `INFO` (`MEDIUM` in `diff`) | `ENTRYPOINT` changed (`HIGH` when Compose sets `command:` without `entrypoint:`) |
| 6 | [`ENV_DEFAULT_CHANGED`](docs/rules/ENV_DEFAULT_CHANGED.md) | `HIGH` / `MEDIUM` / `INFO` | Non-ignored `ENV` default changed without Compose override (`HIGH` if path hits mount/`command:`, `MEDIUM` config var, `INFO` unmounted runtime path or stateful-DB versioned subdir inside same mount; filters build-metadata markers) |
| 7 | [`ENV_DEFAULT_REMOVED`](docs/rules/ENV_DEFAULT_REMOVED.md) | `MEDIUM` | Non-ignored `ENV` default removed when not set in Compose `environment:` or `env_file:` |
| 8 | [`EXPOSED_PORT_CHANGED`](docs/rules/EXPOSED_PORT_CHANGED.md) | `MEDIUM` | Compose-mapped port was `EXPOSE`d in the current image and is absent in the target image |
| 9 | [`HEALTHCHECK_CHANGED`](docs/rules/HEALTHCHECK_CHANGED.md) | `HIGH` / `MEDIUM` (`INFO` in `diff`) | `HEALTHCHECK` removed (`HIGH`) or changed (`MEDIUM`) while another service uses `depends_on: condition: service_healthy` |
| 10 | [`WORKDIR_CHANGED`](docs/rules/WORKDIR_CHANGED.md) | `MEDIUM` (`INFO` in `diff`) | `WORKDIR` changed without Compose `working_dir:` while `command:` uses a relative path |
| 11 | [`CMD_CHANGED`](docs/rules/CMD_CHANGED.md) | `MEDIUM` / `INFO` | `CMD` changed without Compose `command:`/`entrypoint:` (`MEDIUM` when image has no `ENTRYPOINT`) |
| 12 | [`STOPSIGNAL_CHANGED`](docs/rules/STOPSIGNAL_CHANGED.md) | `INFO` | `STOPSIGNAL` changed (normalizing numeric/short signal aliases like `15`/`TERM` → `SIGTERM`) |
| 13 | [`MAJOR_VERSION_BUMP`](docs/rules/MAJOR_VERSION_BUMP.md) | `HIGH` / `INFO` | Semver major version jump on same repo (`HIGH` for stateful databases with mounts; `INFO` otherwise; skips CalVer) |
| 14 | [`IMAGE_REPO_CHANGED`](docs/rules/IMAGE_REPO_CHANGED.md) | `MEDIUM` | Normalized image repository changed (e.g., `mysql` → `mariadb`) |
| 15 | [`UNPINNED_TAG`](docs/rules/UNPINNED_TAG.md) | `INFO` | Current or target ref uses `:latest` or omits a tag/digest (never fails, even with `--strict`) |
| 16 | [`BASE_OS_SHIFT`](docs/rules/BASE_OS_SHIFT.md) | `MEDIUM` / `INFO` | Base OS/libc family changed (`debian/glibc` ↔ `alpine/musl` ↔ `distroless`); escalates to `MEDIUM` with Compose `command:` or `CMD-SHELL` healthcheck |
| 17 | [`RELEASE_NOTES_ADVISORY`](docs/rules/RELEASE_NOTES_ADVISORY.md) | `MEDIUM` / `INFO` *(advisory-only)* | Upstream GitHub release notes mention breaking keywords, your configured env keys/mounts, or `command:` flags (`GITHUB_TOKEN`-aware; gracefully skips if unavailable; disable with `--no-releases`) |

### Embedded Known-Breaks Knowledge Base (10)

| # | Rule ID | Severity | What it catches |
|---|---|---|---|
| 18 | [`KB_NEXTCLOUD_SKIPPED_MAJOR`](docs/rules/KB_NEXTCLOUD_SKIPPED_MAJOR.md) | `CRITICAL` | Nextcloud skipped major versions (e.g. 28 → 30) or major downgrades |
| 19 | [`KB_TRAEFIK_V2_TO_V3`](docs/rules/KB_TRAEFIK_V2_TO_V3.md) | `HIGH` | Traefik v2 → v3 router matcher syntax removal |
| 20 | [`KB_POSTGRES_PGVECTOR_IMMICH`](docs/rules/KB_POSTGRES_PGVECTOR_IMMICH.md) | `HIGH` | Immich `< 1.133.0` → `>= 1.133.0` VectorChord Postgres extension migration |
| 21 | [`KB_AUTHENTIK_REDIS_REMOVAL`](docs/rules/KB_AUTHENTIK_REDIS_REMOVAL.md) | `HIGH` | Authentik `< 2025.10` → `>= 2025.10` external Redis removal |
| 22 | [`KB_AUTHELIA_V4_38_CONFIG`](docs/rules/KB_AUTHELIA_V4_38_CONFIG.md) | `MEDIUM` | Authelia `<= 4.37` → `>= 4.38` deprecated YAML/env config keys (removed in v5) |
| 23 | [`KB_KEYCLOAK_QUARKUS_HOSTNAME`](docs/rules/KB_KEYCLOAK_QUARKUS_HOSTNAME.md) | `HIGH` | Keycloak 24 → 25+ hostname v2 (`KC_HOSTNAME`) migration |
| 24 | [`KB_PAPERLESS_NGX_REDIS`](docs/rules/KB_PAPERLESS_NGX_REDIS.md) | `HIGH` | Paperless-ngx v1 → v2 env/broker config changes and dropped ARMv7 builds |
| 25 | [`KB_GITEA_ROOTLESS_PATHS`](docs/rules/KB_GITEA_ROOTLESS_PATHS.md) | `HIGH` | Gitea standard (`/data`) ↔ `-rootless` (`/var/lib/gitea`, UID 1000) switch |
| 26 | [`KB_GRAFANA_ANGULAR_REMOVED`](docs/rules/KB_GRAFANA_ANGULAR_REMOVED.md) | `HIGH` | Grafana 10 → 11 AngularJS plugin/panel removal |
| 27 | [`KB_MARIADB_AUTO_UPGRADE`](docs/rules/KB_MARIADB_AUTO_UPGRADE.md) | `HIGH` | MariaDB 10.x → 11+ `MARIADB_AUTO_UPGRADE=1` / `mariadb-upgrade` requirement |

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
