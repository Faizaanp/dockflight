# `ENV_DEFAULT_REMOVED`

**Severity:** `MEDIUM` (Exit code `0`, or `1` with `--strict`)

## When It Triggers

Triggers when a non-ignored `ENV` key that was defined in `oldRef` is completely removed in `newRef`, and your service does not set that variable in `environment:` or `env_file:` in `compose.yaml`.

## Real-World Example

A base or application image drops a previously bundled default such as `REDIS_HOST=localhost` or `APP_MODE=production`. Without a fallback in `compose.yaml`, the application may start in an unintended mode or fail at startup due to a missing environment variable.

## How to Fix in `compose.yaml`

Check upstream release notes to see whether the variable was deprecated or simply no longer given a default. If your workload still relies on the old value, set it explicitly in `compose.yaml`:

```yaml
services:
  app:
    environment:
      APP_MODE: production
```
