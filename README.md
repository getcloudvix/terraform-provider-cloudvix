# terraform-provider-cloudvix
Terraform and OpenTofu provider for [Cloudvix](https://cloudvix.com) virtual servers (EU locations, hourly or daily billing from a prepaid balance).

**Version 0.1.4** (published). Registry: [registry.terraform.io/providers/getcloudvix/cloudvix](https://registry.terraform.io/providers/getcloudvix/cloudvix). Step-by-step guide on the site: [cloudvix.com/docs/terraform](https://cloudvix.com/docs/terraform). Full reference for every resource and data source is in [`docs/`](docs/).

## What it does

- Orders, powers on and off, and deletes servers (`cloudvix_server`).
- Manages SSH keys (`cloudvix_ssh_key`) and server snapshots (`cloudvix_snapshot`).
- Reads locations, images and plans so nothing is hard-coded (`cloudvix_locations`, `cloudvix_images`, `cloudvix_plans`).
- Reads your account and prepaid balance (`cloudvix_account`, `cloudvix_balance`).
- Guards your costs: `max_hourly_price`, a dedicated key with its own server count and spend limit, safe retries.

## Install

```hcl
terraform {
  required_providers {
    cloudvix = {
      source  = "getcloudvix/cloudvix"
      version = "~> 0.1"
    }
  }
}

# Key from the environment: export CLOUDVIX_API_KEY=cvx_...
provider "cloudvix" {}

data "cloudvix_locations" "all" {}
data "cloudvix_images" "all" {}
data "cloudvix_plans" "all" {}
```

Create a dedicated API key per project in the Cloudvix console (API and MCP) with only the rights the configuration needs, and set a server count and spend limit on it. The provider never logs the key. Plain `http://` addresses are refused.

## Help and security

- Bugs and questions: [open an issue](https://github.com/getcloudvix/terraform-provider-cloudvix/issues).
- Security reports: see [SECURITY.md](SECURITY.md); please do not open a public issue.
- Changes: [CHANGELOG.md](CHANGELOG.md). Contributing: [CONTRIBUTING.md](CONTRIBUTING.md). License: MIT.

## Develop

```bash
go test -race ./...
```

## Resources and data sources

| Name | Kind | Needs the key right |
|---|---|---|
| `cloudvix_ssh_key` | resource (import by id), data source (by id or name) | `ssh_keys:write` (data source: `read`) |
| `cloudvix_server` | resource (import by id) | `servers:write`, `servers:power`, `servers:delete` (+ `servers:user_data` when `user_data` is set) |
| `cloudvix_snapshot` | resource (import `server_id/snapshot_id`) | `snapshots:write`; destroy needs `snapshots:delete` and the key permission "Allow snapshot deletes" |
| `cloudvix_locations`, `cloudvix_images`, `cloudvix_plans` | data sources | `read` |
| `cloudvix_account` | data source | `read` |
| `cloudvix_balance` | data source | `billing:read` (not part of the "CI / Terraform" preset) |

```hcl
resource "cloudvix_ssh_key" "me" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}
```

Your key is already in the account? Use `data "cloudvix_ssh_key"` with its `name` and pass `.id` as `ssh_key_id` (see the docs); do not import it, destroy would delete it.

A private key is refused before anything is sent. If the same public key is already in your account under another name, apply stops and tells you to import it.

```hcl
provider "cloudvix" {
  max_hourly_price = "0.05" # refuse any server dearer than this per hour
}

resource "cloudvix_server" "web" {
  name       = "web-1"
  location   = "DE"
  image      = "ubuntu-24.04"
  plan       = "cvx-core-2"
  ssh_key_id = cloudvix_ssh_key.me.id
}

output "ip" { value = cloudvix_server.web.ipv4 }
```

Good to know:

- **Hourly or daily billing only** (paid from your prepaid balance). Monthly and yearly need a card payment, which Terraform cannot make.
- **SSH key access only.** A root password cannot be read back safely, so it is not offered.
- **In place: `power_state` and a bigger `plan`.** An upgrade keeps the disk and address, restarts a running server once and cannot be undone. A smaller `plan`, or a change of `name`, `location`, `image`, `billing` or `ssh_key_id`, replaces the server; the plan output shows that.
- **Safe retries.** Every order and delete carries an `Idempotency-Key`; a retry after a timeout cannot order twice.
- **Waiting.** Create waits for `running` (`create_timeout_minutes`, default 10). On timeout the server stays in state as tainted. A server that fails to be created is cleaned up (nothing was charged).
- **Delete** sends the server's exact name as the API requires.
- **`max_hourly_price`** is checked against the price estimate before ordering and against the price of the created server; for `daily` servers it is compared with the hourly price. `max_hourly_price = ""` switches the limit off, also over the environment variable.
- **Interrupted apply.** If an order may have reached Cloudvix but the answer was lost, the error says so: check your servers list before applying again, or you could pay for two.
- **Import** works by server id. A server that has no SSH key (ordered with a password elsewhere) will be planned for replacement because `ssh_key_id` is required here.
- **`promo_code`** (optional) is a discount on the first month, sent only with the order. Changing or removing it later does nothing to the server. A code works once per account, so remove it before you replace the server.
- Changing or removing `user_data` replaces the server, since it only runs at first boot.
- `user_data` is sensitive, runs as root at first boot and is kept in state: keep your state private.

```hcl
resource "cloudvix_snapshot" "before_upgrade" {
  server_id = cloudvix_server.web.id
  name      = "before-upgrade"
}
```

A snapshot cannot be changed: a new name or server replaces it. Restoring a server from a snapshot is done in the console.
