# `KB_AUTHENTIK_REDIS_REMOVAL`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `goauthentik/server` or `beryju/authentik` upgrades from `< 2025.10` to `>= 2025.10`.

## Why It Breaks

Authentik `2025.10` removed its external Redis dependency and moved caching/sessions into PostgreSQL. Legacy `AUTHENTIK_REDIS__*` environment variables and Compose `depends_on` entries for Redis become obsolete or fail validation.

## How to Fix

Review the Authentik `2025.10` release notes, remove obsolete Redis services and `AUTHENTIK_REDIS__*` environment variables from your Compose file, and confirm your PostgreSQL connection settings.
