# `MAJOR_VERSION_BUMP`

**Severity:**
- `HIGH` (Exit code `1`) when the normalized image repository is in the stateful database allowlist (`postgres`, `mysql`, `mariadb`, `mongo`, `redis`, `valkey`, `elasticsearch`, `opensearch`).
- `INFO` (Exit code `0`) for all other same-repository image updates.

## When It Triggers

Triggers in both Compose (`dockflight check`) and standalone (`dockflight diff`) modes when `oldRef` and `newRef` share the same normalized repository identity (for example, `library/postgres`) and strict semver major-version parsing finds `newMajor > oldMajor` (stripping leading `v`/`V` and flavor suffixes like `-alpine` or `-bookworm`).

Calendar-versioned tags (such as `2025.12` -> `2026.01`, `24.04` -> `26.04`, `ubuntu:24.10`, or compact dates like `20260101`), `:latest`, unparseable tags, and cross-repository switches (handled by `IMAGE_REPO_CHANGED`) are skipped.

## Real-World Example

Updating `postgres:17-alpine` to `postgres:18-alpine` or `redis:7` to `redis:8`: even if OCI metadata fields match, major database versions often introduce on-disk format changes, deprecated config directives, or breaking query/protocol changes that OCI metadata cannot inspect.

## How to Fix in `compose.yaml`

1. Back up persistent volumes before upgrading.
2. Read the upstream major-version release notes and migration guide (for example, `pg_dumpall` / `pg_upgrade` for PostgreSQL).
3. If you are not ready for a major upgrade, pin the previous major tag in `compose.yaml`:

```yaml
services:
  db:
    image: postgres:17-alpine
```

> **Scope note:** `dockflight` inspects OCI image contract metadata and tag versions only; it does not check application config syntax or on-disk database format migrations.
