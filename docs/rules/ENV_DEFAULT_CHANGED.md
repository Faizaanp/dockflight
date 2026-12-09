# `ENV_DEFAULT_CHANGED`

**Severity:**
- `HIGH` (Exit code `1`) when a path-like `ENV` default changes (not covered by `DATA_PATH_OUTSIDE_MOUNT`) and either the old or new path overlaps a Compose mount or appears in `command:`.
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) when a non-path configuration `ENV` default changes (or in standalone `dockflight diff` mode for changed defaults).
- `INFO` (Exit code `0`) when an unmounted path-like runtime `ENV` (such as `JAVA_HOME` or `PYTHONHOME`) changes without overlapping any mount or `command:`, when both old and new data paths of a stateful database stay inside the same Compose mount during a major version bump (where `MAJOR_VERSION_BUMP` is already `HIGH`), or when a new `ENV` is added in standalone `dockflight diff` mode.

## When It Triggers

Triggers when a non-ignored image `ENV` key changes value between `oldRef` and `newRef` and is not already overridden in your service's `environment:` or `env_file:` in `compose.yaml`. Build and packaging metadata noise (`PATH`, `*_VERSION`, `*_SHA256`, `*_SHA512`, `*_DOWNLOAD_URL`, `PKG_RELEASE`, `NJS_RELEASE`, `DYNPKG_RELEASE`, `GPG_KEY`, `GPG_KEYS`, `PG_MAJOR`, `DEBIAN_FRONTEND`, `LANG`, `TZ`, `LC_*`, `BUILD_*`) is filtered out automatically.

## Real-World Example

An image updates a default config location such as `APP_CONFIG_DIR=/etc/app` to `/etc/app/v2` while your `compose.yaml` mounts `./config:/etc/app` (`HIGH`), or changes a runtime default like `NODE_ENV` or `LISTEN_ADDR` (`MEDIUM`).

## How to Fix in `compose.yaml`

If your deployment depends on the previous default value, pin it explicitly under `environment:` in `compose.yaml`:

```yaml
services:
  app:
    environment:
      APP_CONFIG_DIR: /etc/app
```

Otherwise, update your Compose mounts or configuration files to align with the new default.
