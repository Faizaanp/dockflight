# `RELEASE_NOTES_ADVISORY`

**Severity:**
- `MEDIUM` (Exit code `0` by default; `1` with `--strict`) when upstream GitHub release notes for the target tag contain breaking-change keywords **and** mention at least one of your service's configured `environment:` / `env_file:` variable names or `volumes:` mount paths.
- `INFO` (Exit code `0`, even with `--strict`) when upstream release notes contain breaking-change keywords without mentioning your configured settings, or mention your configured settings without breaking-change keywords.
- Strictly advisory: `RELEASE_NOTES_ADVISORY` **never** emits `HIGH` or `CRITICAL`.

## When It Triggers

Triggers in `dockflight check` when the target image tag changes and `dockflight` resolves an upstream GitHub repository from either:

1. The image's `org.opencontainers.image.source` OCI label, or
2. A curated fallback map for popular official images that omit OCI source labels (such as `library/redis`, `library/valkey`, `library/traefik`, `library/caddy`, `grafana/grafana`, and `immich/server`).

`dockflight` queries the GitHub Releases API (authenticating with `GITHUB_TOKEN` as a `Bearer` token when set to raise API rate limits), matches the target release tag, and scans the release notes for breaking-change keywords alongside boundary-checked references to your Compose service's environment key names and container mount paths. It skips draft releases, ignores unrelated prereleases unless you are targeting a prerelease, and never sends secret values to GitHub.

If the environment is offline, GitHub returns a rate-limit or API error, no repository can be resolved, or no matching release notes are found, `dockflight` degrades gracefully by omitting the advisory finding without failing the run. Pass `--no-releases` to disable GitHub release-notes lookups completely.

## Real-World Example

Updating `traefik:v2.11` to `traefik:v3.0.0` where your `compose.yaml` mounts `/etc/traefik` and sets `TRAEFIK_API_DASHBOARD`: upstream release notes for `v3.0.0` highlight breaking changes affecting `/etc/traefik` configuration and `TRAEFIK_API_DASHBOARD`. Even when OCI container metadata itself is unchanged, `RELEASE_NOTES_ADVISORY` flags the upstream changelog entry (`MEDIUM`) with a direct link to the release notes.

## How to Fix in `compose.yaml`

1. Open the linked upstream release notes URL and review the breaking-change / migration section for your configured flags and mounted paths.
2. Update your application configuration files, Compose `environment:` keys, or `volumes:` mounts before deploying, or pin the previous image tag until ready:

```yaml
services:
  proxy:
    image: traefik:v2.11
```

3. To skip upstream GitHub release-notes scanning (for example, in air-gapped environments), run:

```bash
dockflight check --no-releases --target proxy=traefik:v3.0.0
```

> **Scope note:** `dockflight` inspects OCI image contract metadata and advisory GitHub release-note signals only; it does not check application config syntax, database on-disk format migrations, or scripts inside image layers. Read upstream release notes.
