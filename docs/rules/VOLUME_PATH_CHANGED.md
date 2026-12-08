# `VOLUME_PATH_CHANGED`

**Severity:**
- `HIGH` (Exit code `1`) when the image removes a declared `VOLUME` that your `compose.yaml` currently mounts (and it was not already grouped into `DATA_PATH_OUTSIDE_MOUNT` or replaced by a covering parent `VOLUME` inside the same mount).
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) when the target image declares a new `VOLUME` not covered by any mount in `compose.yaml`, or in standalone `dockflight diff` mode.
- `INFO` (Exit code `0`) when the image drops `VOLUME` metadata without adding any new `VOLUME` while keeping `WORKDIR` inside your mount (e.g., `redis:7` → `redis:8`), or when the image generalizes a `VOLUME` to a parent directory while you explicitly pin the data-path `ENV` (e.g., `PGDATA`) in `compose.yaml`.

## When It Triggers

- **Removed mounted `VOLUME` (`HIGH`):** `oldRef` declared `VOLUME /some/path`, `newRef` no longer declares it, and your service mounts `/some/path` (or a parent mount covers it).
- **New unmounted `VOLUME` (`MEDIUM`):** `newRef` declares a `VOLUME` path that no service mount in `compose.yaml` covers, meaning Docker will silently create an anonymous volume at runtime.

## Real-World Example

An application image moves its state directory from `VOLUME /data` to `VOLUME /var/lib/app` without changing an `ENV` variable. Existing `compose.yaml` mounts `./data:/data`, leaving `/var/lib/app` unmounted in an ephemeral anonymous volume that is lost when the container is recreated.

## How to Fix in `compose.yaml`

- Check upstream release notes to confirm where persistent data is now stored.
- Migrate existing data if needed, and update `volumes:` in `compose.yaml` to mount a named volume or host directory at the new `VOLUME` path:

```yaml
services:
  app:
    volumes:
      - app_data:/var/lib/app
```

> **Scope note:** `dockflight` detects declared `VOLUME` metadata changes only; files written by scripts without a `VOLUME` instruction are not tracked.
