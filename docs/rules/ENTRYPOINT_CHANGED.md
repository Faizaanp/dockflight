# `ENTRYPOINT_CHANGED`

**Severity:**
- `HIGH` (Exit code `1`) in Compose mode when your service defines `command:` without an explicit `entrypoint:`.
- `INFO` (Exit code `0`) in Compose mode when your service defines an explicit `entrypoint:` (which overrides the image entrypoint) or sets neither `command:` nor `entrypoint:`.
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) in standalone `dockflight diff` mode.

## When It Triggers

Triggers when `Config.Entrypoint` differs between `oldRef` and `newRef`. When your `compose.yaml` passes custom arguments via `command:`, those arguments are appended to the new image's `ENTRYPOINT` binary or wrapper script.

## Real-World Example

An image changes `ENTRYPOINT` from `["/docker-entrypoint.sh"]` (which accepted a subcommand like `server --port 8080`) to `["/usr/bin/myapp", "serve"]`. Your `compose.yaml` still has `command: ["server", "--port", "8080"]`, causing the container to invoke `/usr/bin/myapp serve server --port 8080` and exit with a CLI argument error.

## How to Fix in `compose.yaml`

- Review the new image's `ENTRYPOINT` and adjust `command:` flags or subcommands in `compose.yaml` to match.
- If you must preserve the exact executable invocation, set `entrypoint:` explicitly in `compose.yaml` (noting that setting `entrypoint:` in Compose also clears the image's default `CMD`).
