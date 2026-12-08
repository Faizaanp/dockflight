# `UNPINNED_TAG`

**Severity:** `INFO` (Exit code `0`, even with `--strict`)

## When It Triggers

Triggers in both Compose (`dockflight check`) and standalone (`dockflight diff`) modes when either `oldRef` or `newRef` omits an explicit tag/digest (e.g., `postgres`) or uses the mutable `:latest` tag without a `@sha256:...` digest pin.

Because `UNPINNED_TAG` has severity `INFO`, it **never** causes a non-zero exit code—even when `--strict` is enabled.

## Real-World Example

Your `compose.yaml` specifies `image: traefik:latest` or `image: nginx`. The remote tag can move silently upstream between checks, so `dockflight`'s output reflects only the remote registry state at the time the command ran.

## How to Fix in `compose.yaml`

Pin an explicit version tag (or tag + digest) in `compose.yaml` for reproducible deployments and predictable contract diffs:

```yaml
services:
  proxy:
    image: traefik:v3.3
```
