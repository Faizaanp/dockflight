# `PLATFORM_DROPPED`

**Severity:** `CRITICAL` (Exit code `2`)

## When It Triggers

Triggers when the target image (`newRef`) does not support the requested `--platform` (default: `linux/<host-GOARCH>`):

- A multi-arch OCI/Docker manifest index has no descriptor matching your target OS/architecture/variant.
- A single-platform manifest's `os`, `architecture`, or `variant` does not match your target `--platform`.

This rule runs first—even if `oldRef` and `newRef` share the same digest—and halts further rule evaluation for that image because the container cannot run on your target host.

## Real-World Example

An upstream project drops `linux/arm64` builds in a new release (for example, switching to `linux/amd64`-only base dependencies). Running `dockflight check --platform linux/arm64 --target app=example/app:2.0` catches the missing `linux/arm64` manifest before `docker compose pull` fails or deploys an unexecutable binary (`exec format error`).

## How to Fix in `compose.yaml`

- Pin `image:` to a tag or digest that includes your target platform, or wait for upstream to restore multi-arch builds.
- If you intentionally run an emulated architecture (for example, `linux/amd64` on an `arm64` host via QEMU/Rosetta), set `platform: linux/amd64` in `compose.yaml` and pass `--platform linux/amd64` to `dockflight`.

> **Scope note:** `dockflight` checks OCI platform descriptors and config metadata only; runtime compatibility of emulation layers is not checked.
