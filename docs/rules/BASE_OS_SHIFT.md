# `BASE_OS_SHIFT`

**Severity:**
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) when the target image uses a `CMD-SHELL` `HEALTHCHECK` or (in Compose mode) the service sets an explicit `command:`.
- `INFO` (Exit code `0`) otherwise in Compose mode or standalone `dockflight diff` mode.

## When It Triggers

Triggers when the detected base OS/libc family changes between `oldRef` and `newRef` (across `distroless`, `alpine/musl`, and `debian/glibc`), as classified from `org.opencontainers.image.base.name` labels, image tags, or official base repositories.

## Real-World Example

An upstream image switches from a Debian/glibc base (`python:3.12-bookworm`) to Alpine/musl (`python:3.12-alpine`) or distroless (`gcr.io/distroless/static-debian12`).

- Switching to **`distroless`** removes `/bin/sh` and standard shell utilities, breaking `sh -c` Compose `command:` overrides and `CMD-SHELL` healthchecks.
- Switching to **`alpine/musl`** replaces glibc and GNU coreutils with musl libc and BusyBox `ash`, which can change shell flag behavior, DNS search-domain resolution, locale support, or binary compatibility.

## How to Fix in `compose.yaml`

Verify any explicit `command:` or `healthcheck:` entries against the new base runtime, use exec-form arrays instead of shell wrappers on distroless images, or select an image tag matching your expected libc/shell family:

```yaml
services:
  app:
    # Prefer exec-form commands when targeting distroless or minimal bases
    command: ["/app/server", "--port=8080"]
    healthcheck:
      test: ["CMD", "/app/server", "health"]
```
