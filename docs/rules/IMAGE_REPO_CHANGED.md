# `IMAGE_REPO_CHANGED`

**Severity:** `MEDIUM` (Exit code `0`, or `1` with `--strict`)

## When It Triggers

Triggers in both Compose (`dockflight check`) and standalone (`dockflight diff`) modes when the normalized repository identity of `oldRef` differs from `newRef` (for example, `library/mysql` -> `library/mariadb` or `library/redis` -> `valkey/valkey`). When repositories differ, `MAJOR_VERSION_BUMP` is skipped because tag numbers across different projects are not comparable.

## Real-World Example

Migrating a Compose service from `mysql:8` to `mariadb:11`, or from `redis:7` to `valkey/valkey:8`. Even when ports and mount paths appear compatible in OCI metadata, different projects may have subtle config file, privilege table, or on-disk storage incompatibilities.

## How to Fix in `compose.yaml`

- Confirm the repository change in `image:` is intentional.
- Back up existing volumes and follow the target project's cross-engine migration guide before starting the container against existing data.
- Keep `image:` pinned to the original repository if the change was unintentional.
