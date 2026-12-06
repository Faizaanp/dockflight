# `CMD_CHANGED`

**Severity:**
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) in Compose mode when the target image has no `ENTRYPOINT` (`len(Entrypoint) == 0`).
- `INFO` (Exit code `0`) in Compose mode when the target image has a non-empty `ENTRYPOINT`, or in standalone `dockflight diff` mode.

## When It Triggers

Triggers when `Config.Cmd` changes between `oldRef` and `newRef`, and (in Compose mode) your service sets neither `command:` nor `entrypoint:` in `compose.yaml` (recall that setting `entrypoint:` in Compose also clears the image's default `CMD`).

## Real-World Example

A container image changes its default `CMD` from `["nginx", "-g", "daemon off;"]` to `["nginx-debug", "-g", "daemon off;"]` or modifies default startup flags passed to its entrypoint.

## How to Fix in `compose.yaml`

If you want to keep the previous startup command or flags regardless of upstream defaults, specify `command:` explicitly in `compose.yaml`:

```yaml
services:
  web:
    command: ["nginx", "-g", "daemon off;"]
```
