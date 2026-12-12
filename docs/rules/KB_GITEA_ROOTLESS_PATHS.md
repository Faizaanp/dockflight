# `KB_GITEA_ROOTLESS_PATHS`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `gitea/gitea` switches between the standard image and the `-rootless` variant (detected via tag segments or digest-pinned image configuration).

## Why It Breaks

Standard Gitea uses `/data`, s6-overlay, and root initialization, whereas `-rootless` uses `/var/lib/gitea`, UID `1000`, and different default ports (`3000`/`2222`). Switching variants without migrating mounts and ownership risks empty repositories or permission errors.

## How to Fix

Keep the same Gitea image variant, or migrate volume mount paths (`/data` ↔ `/var/lib/gitea`), `app.ini` paths, port mappings, and host directory ownership (UID `1000`) before restarting.
