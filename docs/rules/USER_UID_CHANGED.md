# `USER_UID_CHANGED`

**Severity:**
- `CRITICAL` (Exit code `2`) when both `oldRef` and `newRef` use numeric UIDs (or default root `""` = UID `0`) and the service has at least one `bind` mount.
- `HIGH` (Exit code `1`) when both sides use numeric UIDs and the service uses named volumes or `tmpfs` mounts only.
- `MEDIUM` (Exit code `0`, or `1` with `--strict`) when either side uses a non-numeric username (since UID resolution lives inside `/etc/passwd` in image layers), or in standalone `dockflight diff` mode.

## When It Triggers

Triggers when the image's `Config.User` changes between `oldRef` and `newRef`, your service has at least one mount in `compose.yaml`, and `compose.yaml` does not set an explicit `user:` override.

## Real-World Example

A hardened image switches from root (`USER ""`) or `USER 1000` to `USER 10001:10001` while your `compose.yaml` bind-mounts `./config:/config` owned by UID `1000` on the host. After updating, the container fails immediately with `EACCES: permission denied` when writing to `/config`.

## How to Fix in `compose.yaml`

Either pin the previous UID in `compose.yaml` (if supported by the image):

```yaml
services:
  app:
    user: "1000:1000"
```

Or update ownership on the host bind mount or volume to match the new container UID (`chown -R 10001:10001 ./config`) before starting the updated container.
