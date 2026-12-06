# dockflight

**Compose-aware OCI image-contract diff, run before you update.**

`dockflight` catches image-contract changes that collide with your Docker Compose setup before you pull: data paths (`PGDATA`), container UIDs, dropped CPU architectures, `ENTRYPOINT`/`CMD` shifts, exposed ports, `ENV` defaults, `WORKDIR`, and `HEALTHCHECK` removals.

> **Scope notice:**
> **Checked:** OCI image contract (`platform`, `env`, `user`, `entrypoint`/`cmd`, `ports`, `volumes`, `workdir`, `healthcheck`, `stopsignal`).
> **Not checked:** application config syntax, database on-disk format migrations, or scripts inside image layers. Always read upstream release notes.

---

## Install & Build

Requires Go 1.25+.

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
dockflight check --target db=postgres:18
# Or use tag-only shorthand (keeps registry and repository):
dockflight check --target db=:18
```

Example output (catching the Postgres 17 → 18 `PGDATA` mount collision):

```text
Scanning compose.yaml (1 targeted service(s), platform: linux/amd64)...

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

### 2. Compare two Compose files (`--base-file`) or a Git branch (`--git-base`)

Evaluates rules against the **new** Compose configuration so PRs that already update mounts/env alongside an image bump pass cleanly:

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
| `dockflight check` | Compose-aware check. Requires exactly one of `--target`, `--base-file`, or `--git-base`. |

### Flags

| Flag | Default | Description |
|---|---|---|
| `--format` | `table` | Output format: `table`, `json`, or `markdown` |
| `--platform` | `linux/<GOARCH>` | Target container platform (e.g. `linux/amd64`, `linux/arm64`) |
| `--strict` | `false` | Escalate `MEDIUM` findings to exit code `1` |
| `--no-cache` | `false` | Bypass local content-addressed digest/config cache |
| `--concurrency` | `4` | Max concurrent registry checks |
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

## Rules Index

All 15 built-in rules are documented under [`docs/rules/`](docs/rules/):

- [`PLATFORM_DROPPED`](docs/rules/PLATFORM_DROPPED.md)
- [`DATA_PATH_OUTSIDE_MOUNT`](docs/rules/DATA_PATH_OUTSIDE_MOUNT.md)
- [`VOLUME_PATH_CHANGED`](docs/rules/VOLUME_PATH_CHANGED.md)
- [`USER_UID_CHANGED`](docs/rules/USER_UID_CHANGED.md)
- [`ENTRYPOINT_CHANGED`](docs/rules/ENTRYPOINT_CHANGED.md)
- [`ENV_DEFAULT_CHANGED`](docs/rules/ENV_DEFAULT_CHANGED.md)
- [`ENV_DEFAULT_REMOVED`](docs/rules/ENV_DEFAULT_REMOVED.md)
- [`EXPOSED_PORT_CHANGED`](docs/rules/EXPOSED_PORT_CHANGED.md)
- [`HEALTHCHECK_CHANGED`](docs/rules/HEALTHCHECK_CHANGED.md)
- [`WORKDIR_CHANGED`](docs/rules/WORKDIR_CHANGED.md)
- [`CMD_CHANGED`](docs/rules/CMD_CHANGED.md)
- [`STOPSIGNAL_CHANGED`](docs/rules/STOPSIGNAL_CHANGED.md)
- [`MAJOR_VERSION_BUMP`](docs/rules/MAJOR_VERSION_BUMP.md)
- [`IMAGE_REPO_CHANGED`](docs/rules/IMAGE_REPO_CHANGED.md)
- [`UNPINNED_TAG`](docs/rules/UNPINNED_TAG.md)

---

## License

MIT
