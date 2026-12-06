# `WORKDIR_CHANGED`

**Severity:**
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) in Compose mode.
- `INFO` (Exit code `0`) in standalone `dockflight diff` mode.

## When It Triggers

In Compose mode, triggers when **all** of the following are true:

1. `Config.WorkingDir` changes between `oldRef` and `newRef`.
2. Your service does not set an explicit `working_dir:` in `compose.yaml`.
3. Your service's `command:` contains a relative path token (such as `./config.yml`, `../scripts/start.sh`, or `conf/app.toml`).

## Real-World Example

An image changes `WORKDIR` from `/app` to `/opt/app`. Your `compose.yaml` specifies `command: ["./bin/server", "--config", "conf/prod.yml"]` without setting `working_dir:`. After updating, relative paths resolve against `/opt/app` instead of `/app`, causing file-not-found startup errors.

## How to Fix in `compose.yaml`

Either set `working_dir:` explicitly in `compose.yaml` or switch `command:` arguments to absolute paths:

```yaml
services:
  app:
    working_dir: /app
    command: ["./bin/server", "--config", "conf/prod.yml"]
```
