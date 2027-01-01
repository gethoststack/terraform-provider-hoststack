# Changelog

## 1.5.0

### Changed

- `hoststack_database.deletion_protection` and `hoststack_environment.is_protected`: left out of the config, the
  current setting is kept. Before, a missing value was planned as `false`, so an unrelated apply turned off
  protection that had been turned on in the dashboard. Only an explicit `false` turns it off now; removing the
  line no longer does.
- A new `hoststack_database` without `deletion_protection` in a Production environment is created with protection
  on; elsewhere it is off. A `terraform destroy` of such a database fails until `deletion_protection = false` is
  applied, so set it from the start on databases you create and destroy, in tests for example. Databases that
  already exist keep their setting.

### Added

- Data source `hoststack_database`: `deletion_protection`.

### Fixed

- Data source `hoststack_database` failed with "Value Conversion Error" in every version since 1.3.0.

## 1.4.1

### Changed

- `hoststack_service`: a new `docker_image` is sent together with `registry_username` and
  `registry_password`. The API no longer carries a stored login over to another registry.

## 1.4.0

### Added

- `hoststack_service.pull_request_previews`: whether pull requests to the service's repository start a preview of
  it. Defaults to `true`. A preview runs with the service's own secrets and databases, so set it to `false` on a
  production service; `auto_deploy` can stay on.

## 1.3.0

### Added

- `hoststack_database.deletion_protection`: the database cannot be deleted while it is `true`.

## 1.2.0

### Added

- `hoststack_verified_domain`: prove the team controls a domain with one `TXT` record at any DNS provider
  (`record_name` / `record_value`). While `verified`, custom domains at or under it verify at once, the team's
  SSO email domain under it can verify through it, and other teams cannot attach host names under it.
  `domain` forces replacement; `status` and `verified_at` follow the record (pending, verified, lapsed after
  72 hours without it). Import by `vdm_…` id.

## 1.1.0

### Added

- `hoststack_service.edge_proxy_lock_platform_url`: with `edge_proxy` set, the `*.hoststack.page` platform URL
  also refuses connections that do not come from that CDN (the dashboard's "Lock the hoststack.page URL to
  that CDN too"). Defaults to `false`; setting `edge_proxy = "none"` turns it off.

## 1.0.0

First release on the Terraform Registry and the OpenTofu Registry, as `gethoststack/hoststack`.

The preview (built from source as `hoststack/hoststack`) is replaced: point `source` at
`gethoststack/hoststack` and run `terraform init -upgrade`. State from the preview is not migrated;
import existing objects instead (every resource supports `terraform import`).

### Resources

- `hoststack_project`
- `hoststack_environment`
- `hoststack_service`: GitHub repository, any https Git URL (with an access token for a private one) or a
  container image (with registry credentials); build and start settings; size; health checks, scaling,
  deploy strategy; WAF, Shield, edge rate and concurrency limits, AI crawler policy; your own machines
  (`machine_id`) and CPU burst; moving between environments in place
- `hoststack_env_var`
- `hoststack_service_link` (injects `DATABASE_URL` and friends)
- `hoststack_database`: Postgres, MySQL, MariaDB, MongoDB, Redis; in-place size, disk and major-version
  upgrades; external access with an IP allowlist; credentials as sensitive attributes
- `hoststack_domain`: custom domains, CDN-fronted domains (`behind_proxy`), redirects, path prefixes
- `hoststack_volume`
- `hoststack_dns_zone`, `hoststack_dns_record`
- `hoststack_uptime_check`
- `hoststack_notification_channel`

### Data sources

- `hoststack_project`, `hoststack_environment`, `hoststack_service`, `hoststack_database`, `hoststack_machine`

### Provider

- `team_id` accepts a numeric id, a `team_…` id or a slug, and defaults to the API key's own team.
- Retries rate limits and transient server errors; never retries a write that may already have applied.
- A resource deleted outside Terraform is planned for re-creation instead of failing the plan.
