# `KB_AUTHELIA_V4_38_CONFIG`

**Severity:** `MEDIUM` (Exit code `0`, or `1` with `--strict`)

## When It Triggers

Triggers when `authelia/authelia` upgrades from `<= 4.37` to `>= 4.38`.

## Why It Breaks

Authelia `4.38` deprecated legacy YAML and environment configuration keys under `notifier.smtp`, `session`, and `storage` (scheduled for removal in v5) and tightened schema validation in several areas.

## How to Fix

Run `authelia config validate` against your configuration file and migrate deprecated keys (`notifier.smtp.address`, `session.cookies`, `storage.*`) ahead of v5.
