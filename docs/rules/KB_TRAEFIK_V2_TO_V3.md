# `KB_TRAEFIK_V2_TO_V3`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when a `traefik` image (`library/traefik` or `traefik`) upgrades from major version `<= 2` to `>= 3`.

## Why It Breaks

Traefik v3 removed legacy v2 router matcher syntax such as multi-argument `Host(\`a\`, \`b\`)` as well as deprecated v2 middleware and TLS configuration options. Existing labels and dynamic config files fail to load unless migrated.

## How to Fix

Rewrite v2 router matchers to v3 syntax (for example `Host(\`a\`) || Host(\`b\`)`) or temporarily enable `--core.defaultRuleSyntax=v2` while completing your migration.
