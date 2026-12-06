# `EXPOSED_PORT_CHANGED`

**Severity:** `MEDIUM` (Exit code `0`, or `1` with `--strict`)

## When It Triggers

- **Compose mode:** Triggers when a container port mapped in your service's `ports:` (`MappedContainerPorts`, e.g., `"8080:80"` -> `"80/tcp"`) was declared in `oldRef`'s `EXPOSE` metadata and is absent from `newRef`'s `EXPOSE` metadata. Skipped if `oldRef` never declared that port.
- **Standalone `dockflight diff` mode:** Triggers whenever the set of `EXPOSE` ports differs between `oldRef` and `newRef`.

## Real-World Example

A rootless or unprivileged image update switches its default listening port from `80/tcp` to `8080/tcp` (removing `EXPOSE 80` and adding `EXPOSE 8080`). Your `compose.yaml` still maps `"80:80"`, so traffic fails to reach the container after updating.

## How to Fix in `compose.yaml`

Verify the new listening port in the upstream release notes and update the container side of `ports:` in `compose.yaml`:

```yaml
services:
  web:
    ports:
      - "80:8080"
```
