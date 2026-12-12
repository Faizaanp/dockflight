# `KB_PAPERLESS_NGX_REDIS`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `paperless-ngx/paperless-ngx` or `paperlessngx/paperless-ngx` upgrades from major version `<= 1` to `>= 2`.

## Why It Breaks

Paperless-ngx v2 introduces breaking environment variable renames, stricter `PAPERLESS_REDIS` broker URL parsing (Redis 6+ supported), and drops `linux/arm/v7` container builds.

## How to Fix

Review the Paperless-ngx v2 migration notes, update renamed environment variables and `PAPERLESS_REDIS` URLs in your Compose file, and confirm your target platform architecture is supported.
