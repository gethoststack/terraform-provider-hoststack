# Terraform provider for HostStack

Manage [HostStack](https://hoststack.dev) with Terraform or OpenTofu: projects and environments, services
(from a Git repository, a Git URL or a container image, on HostStack hardware or your own machines),
environment variables, managed databases and their links, custom domains, volumes, DNS zones and
records, uptime checks and alert channels.

- Registry: [registry.terraform.io/providers/gethoststack/hoststack](https://registry.terraform.io/providers/gethoststack/hoststack) ·
  [search.opentofu.org/provider/gethoststack/hoststack](https://search.opentofu.org/provider/gethoststack/hoststack)
- Guide: [hoststack.dev/docs/terraform](https://hoststack.dev/docs/terraform)
- Support: [hoststack.dev/contact](https://hoststack.dev/contact)

## Quick start

```hcl
terraform {
  required_providers {
    hoststack = {
      source  = "gethoststack/hoststack"
      version = "~> 1.0"
    }
  }
}

provider "hoststack" {} # HOSTSTACK_API_KEY from the environment

resource "hoststack_project" "shop" {
  name = "shop"
}

resource "hoststack_database" "db" {
  project_id = hoststack_project.shop.id
  name       = "shop-db"
  engine     = "postgres"
}

resource "hoststack_service" "web" {
  project_id    = hoststack_project.shop.id
  name          = "web"
  type          = "web_service"
  github_repo   = "acme/shop"
  branch        = "main"
  start_command = "npm start"
}

# Injects DATABASE_URL into the service.
resource "hoststack_service_link" "db" {
  service_id    = hoststack_service.web.id
  resource_type = "database"
  resource_id   = hoststack_database.db.id
  alias         = "DATABASE"
}

resource "hoststack_domain" "www" {
  service_id = hoststack_service.web.id
  domain     = "www.example.com"
}
```

```sh
export HOSTSTACK_API_KEY=hs_live_...   # Settings → API keys, full access
terraform init
terraform apply
```

Every resource can be imported, so an existing setup made in the dashboard can be brought under
Terraform without recreating anything. The import id of each resource is in its documentation.

## Authentication

| Provider argument | Environment variable | Default                 |
| ----------------- | -------------------- | ----------------------- |
| `api_key`         | `HOSTSTACK_API_KEY`  | — (required)            |
| `team_id`         | `HOSTSTACK_TEAM_ID`  | the API key's own team  |
| `endpoint`        | `HOSTSTACK_API_URL`  | `https://hoststack.dev` |

`team_id` takes the numeric id, the `team_…` id or the team's slug. An agency key can name one of the
client teams it manages.

## Development

```sh
go build ./...
go test ./...          # unit tests
go generate ./...      # regenerate docs/ from the schema, examples/ and templates/
```

Acceptance tests create, import, update and destroy real objects through Terraform. They refuse to
run without an explicit `HOSTSTACK_API_URL`; from the HostStack monorepo,
`scripts/terraform-provider-acc.sh` runs them against a throwaway local API (`TOFU=1` repeats them
under OpenTofu).

To try a local build, point Terraform at it with a
[development override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers):

```hcl
# ~/.terraformrc
provider_installation {
  dev_overrides {
    "gethoststack/hoststack" = "/path/to/terraform-provider-hoststack"
  }
  direct {}
}
```

## Releasing

Releases are cut from the public repository by pushing a `v*` tag; GoReleaser builds every platform,
signs the checksums with the registry GPG key, and both registries pick the release up. See
[`CHANGELOG.md`](./CHANGELOG.md).

## License

MIT
