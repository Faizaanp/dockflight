# `DATA_PATH_OUTSIDE_MOUNT`

**Severity:** `CRITICAL` (Exit code `2`)

## When It Triggers

Triggers in Compose-aware `check` mode when **all** of the following are true:

1. A path-like default `ENV` variable in the image (such as `PGDATA`, `*DATA*`, `*_DIR`, `*_PATH`, `*_HOME`, or any value starting with `/`) changes from `oldVal` to `newVal`.
2. That variable is not ignored (such as `*_VERSION` or `PATH`) and is **not** overridden by your service's `environment:` or `env_file:` in `compose.yaml`.
3. `oldVal` fell inside one of your service's `volumes:` mounts (using POSIX segment-boundary matching), **and** `newVal` falls outside **all** of your service's mounts.

Correlated `VOLUME` additions/removals on that mount are grouped into this single finding rather than emitted separately.

## Real-World Example

Upgrading `postgres:17` to `postgres:18` when `compose.yaml` mounts `pgdata:/var/lib/postgresql/data`:

- `PGDATA` changed from `/var/lib/postgresql/data` to `/var/lib/postgresql/18/docker`.
- `VOLUME` changed from `/var/lib/postgresql/data` to `/var/lib/postgresql`.
- Because `/var/lib/postgresql/18/docker` is outside `/var/lib/postgresql/data`, Postgres 18's entrypoint refuses to start when it detects the legacy mount layout—or, on other images, new writes go into a temporary container/anonymous volume instead of your persistent volume.

## How to Fix in `compose.yaml`

1. **Back up your data first** (for Postgres major upgrades, run `pg_dumpall` before changing tags or mounts).
2. Update your `volumes:` target to cover the new data directory (for Postgres 18, mount `/var/lib/postgresql` and follow upstream migration instructions for moving/reloading data), **or**
3. Override the path variable explicitly in `environment:` (for example, `PGDATA: /var/lib/postgresql/data`) only if the upstream image still supports that layout.

> **Scope note:** `dockflight` inspects OCI metadata and Compose mounts; it does not check on-disk database format migrations. Read upstream release notes before upgrading.
