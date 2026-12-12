# `KB_POSTGRES_PGVECTOR_IMMICH`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `immich-app/immich-server` upgrades from `< 1.133.0` to `>= 1.133.0`.

## Why It Breaks

Immich v1.133.0 replaced the `pgvecto.rs` Postgres extension with `VectorChord`. Upgrading `immich-server` across `1.133.0` without migrating the paired PostgreSQL container to a VectorChord-enabled image breaks startup and vector search.

## How to Fix

Back up your Immich PostgreSQL database, follow the official Immich VectorChord migration guide to switch your database image, and verify the extension loads before upgrading `immich-server`.
