# `KB_KEYCLOAK_QUARKUS_HOSTNAME`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `keycloak/keycloak` upgrades from major version `<= 24` to `>= 25`.

## Why It Breaks

Keycloak 25 replaced legacy hostname v1 options such as `KC_HOSTNAME_STRICT_HTTPS` with hostname v2 (`KC_HOSTNAME` accepting a full URL or hostname). Legacy flags can fail validation or break reverse-proxy and OIDC redirect URLs.

## How to Fix

Migrate to Keycloak hostname v2 options (`KC_HOSTNAME`, `KC_HOSTNAME_STRICT`) and remove `KC_HOSTNAME_STRICT_HTTPS` from your Compose environment configuration.
