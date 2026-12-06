# `STOPSIGNAL_CHANGED`

**Severity:** `INFO` (Exit code `0`)

## When It Triggers

Triggers when `Config.StopSignal` changes between `oldRef` and `newRef` (treating an unset `StopSignal` as the OCI/Docker default `SIGTERM`).

## Real-World Example

An image changes `STOPSIGNAL` from `SIGTERM` to `SIGQUIT` or `SIGINT` (common for Nginx, Postgres, or Erlang/BEAM services) so `docker compose down` or `docker compose stop` triggers graceful connection draining rather than immediate termination. Conversely, switching from `SIGQUIT` back to `SIGTERM` can cause abrupt shutdowns if the process expects `SIGQUIT` for graceful stop.

## How to Fix in `compose.yaml`

No action is required unless your shutdown lifecycle depends on a specific signal. If you need to override the image's `STOPSIGNAL`, set `stop_signal:` explicitly in `compose.yaml`:

```yaml
services:
  web:
    stop_signal: SIGQUIT
```
