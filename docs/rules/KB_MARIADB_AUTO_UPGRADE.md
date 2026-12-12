# `KB_MARIADB_AUTO_UPGRADE`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `mariadb` (`library/mariadb` or `mariadb`) upgrades from major version `<= 10` to `>= 11`, including floating tags such as `:lts` resolved via `MARIADB_VERSION`.

## Why It Breaks

System tables created on MariaDB 10.x require `mariadb-upgrade` when moving to MariaDB 11+. Starting MariaDB 11 without upgrading system tables can cause authentication, privilege, or startup errors.

## How to Fix

Back up your databases first, then set `MARIADB_AUTO_UPGRADE=1` in your Compose service environment (or run `mariadb-upgrade` manually) during the 10.x → 11+ transition.
