# `KB_GRAFANA_ANGULAR_REMOVED`

**Severity:** `HIGH` (Exit code `1`)

## When It Triggers

Triggers when `grafana/grafana` or `grafana/grafana-oss` upgrades from major version `<= 10` to `>= 11`.

## Why It Breaks

Grafana 11 removed legacy AngularJS plugin and panel support. Dashboards and third-party plugins that still depend on AngularJS fail to render or load after upgrading.

## How to Fix

Migrate legacy panels and plugins to React equivalents (for example `graph` → `timeseries`) before upgrading to Grafana 11.
