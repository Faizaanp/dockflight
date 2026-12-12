# `KB_NEXTCLOUD_SKIPPED_MAJOR`

**Severity:** `CRITICAL` (Exit code `2`)

## When It Triggers

Triggers when a `nextcloud` image (`library/nextcloud` or `nextcloud`) skips more than one major release (e.g. `28` → `30`) or downgrades across major releases (e.g. `30` → `28`). Version detection checks the image tag first and falls back to OCI version labels and `NEXTCLOUD_VERSION` for floating tags like `:latest`.

## Why It Breaks

Nextcloud's built-in updater refuses to skip major versions and does not support major downgrades. Jumping multiple major releases can leave database schemas and app migrations in an inconsistent state.

## How to Fix

Upgrade one major release at a time (for example `28` → `29` → `30`), allowing each release to start and finish its migrations before advancing. To roll back a major upgrade, restore from a pre-upgrade backup instead of downgrading the image.
