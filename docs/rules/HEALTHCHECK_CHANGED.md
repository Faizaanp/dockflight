# `HEALTHCHECK_CHANGED`

**Severity:**
- `HIGH` (Exit code `1`) in Compose mode when the image removes or disables (`HEALTHCHECK NONE`) its built-in `HEALTHCHECK` and another service depends on it via `depends_on: condition: service_healthy`.
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) in Compose mode when the image modifies its `HEALTHCHECK` definition while another service uses `condition: service_healthy`.
- `INFO` (Exit code `0`) in standalone `dockflight diff` mode.

## When It Triggers

Triggers when `Config.Healthcheck` changes between `oldRef` and `newRef` and (in Compose mode) at least one other service in `compose.yaml` declares `depends_on` with `condition: service_healthy` targeting this service.

## Real-World Example

A database or cache image drops its built-in `HEALTHCHECK` (or changes it to `NONE`), while your `api` service has:

```yaml
depends_on:
  db:
    condition: service_healthy
```

Without a healthcheck on `db`, `docker compose up` refuses to start `api` or hangs waiting for health status.

## How to Fix in `compose.yaml`

Define an explicit `healthcheck:` block on the service in `compose.yaml` so your `service_healthy` dependency does not rely on upstream image metadata:

```yaml
services:
  db:
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres"]
      interval: 10s
      timeout: 5s
      retries: 5
```
