---
page_title: "Provider: Cloudvix"
description: |-
  Order and manage Cloudvix virtual servers with Terraform or OpenTofu.
---

# Cloudvix provider

Order and manage [Cloudvix](https://cloudvix.com) virtual servers (hourly or daily billing, paid from your prepaid balance) with Terraform or OpenTofu.

The same guide, with the same examples, is on the Cloudvix site: [cloudvix.com/docs/terraform](https://cloudvix.com/docs/terraform).

Terraform and OpenTofu both use `source = "getcloudvix/cloudvix"`. Terraform downloads it from the Terraform Registry; OpenTofu downloads the same namespace from registry.opentofu.org. If `init` cannot find the provider just after a new release, wait a few minutes and run it again.

## Quick start

```terraform
terraform {
  required_providers {
    cloudvix = {
      source  = "getcloudvix/cloudvix"
      version = "~> 0.1"
    }
  }
}

# The API key comes from the environment: export CLOUDVIX_API_KEY=cvx_...
# Use a dedicated key per project, with a server count and spend limit.
provider "cloudvix" {
  max_hourly_price = "0.05"
}

data "cloudvix_plans" "all" {}

resource "cloudvix_ssh_key" "me" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "cloudvix_server" "web" {
  name       = "web-1"
  location   = "DE"
  image      = "ubuntu-24.04"
  plan       = "cvx-core-2"
  ssh_key_id = cloudvix_ssh_key.me.id
}

resource "cloudvix_snapshot" "baseline" {
  server_id = cloudvix_server.web.id
  name      = "baseline"
}

output "ip" {
  value = cloudvix_server.web.ipv4
}
```

```shell
read -rs CLOUDVIX_API_KEY && export CLOUDVIX_API_KEY
terraform init
terraform apply
```

Apply waits until the server is `running`. A server that fails to be created is cleaned up and nothing is charged. The public IPv4 is `cloudvix_server.web.ipv4`. SSH always uses the IP. `hostname` is a free test name on `clvx.app` (`hostname_status` is `ready`, `pending` or `failed`); for production, point your own domain at `ipv4` with an A record.

## Before you start

1. Create one API key per project in the Cloudvix console (API and MCP). A key is shown once and its rights cannot be changed later, so choose them before you create it. Set a server count and a monthly spend limit on the key: they cap what a mistake in a configuration can cost. The "CI / Terraform" preset fits most projects (the Developer set plus deleting servers and snapshots).
2. Export it: `export CLOUDVIX_API_KEY=cvx_...`. Prefer the environment variable so the key stays out of your files and state. The provider never logs the key and refuses an `http://` address.

| Resource or data source | Key rights |
|---|---|
| `cloudvix_ssh_key` | `ssh_keys:write` |
| `cloudvix_server` | `servers:write`, `servers:power`, `servers:delete` (`servers:user_data` when `user_data` is set) |
| `cloudvix_snapshot` | `snapshots:write`; destroying also needs `snapshots:delete` and the key permission "Allow snapshot deletes" |
| `cloudvix_balance` | `billing:read` (not part of the "CI / Terraform" preset) |
| other data sources | `read` |

If a call is refused, the provider returns the API error. A missing right is `403` with code `permission_denied`, and the message names the right. Rights cannot be added to an existing key: create a new key and update `CLOUDVIX_API_KEY`.

## What to know

- **Hourly or daily billing and SSH-key access only.** Both are paid from your prepaid balance. Monthly and yearly servers need a card payment in the dashboard. A root password cannot be read back safely, so servers are ordered with an SSH key.
- **Prices are strings in euros**, exactly as the API shows them (`price_hourly`, `price_daily`, and on plans also `price_monthly` and `price_yearly`). Only hourly and daily can be ordered here.
- **Most changes replace the server.** `power_state` changes in place, and so does `plan` when the new plan is bigger (disk and address are kept, a running server restarts once, no way back). A stopped server is still billed. The plan says "must be replaced" before you confirm. Changing or removing `user_data` also replaces the server: it runs once, as root, at first boot.
- **Safe retries.** Orders and deletes carry an `Idempotency-Key`; a retry cannot order twice. If a connection fails mid-order, the error tells you to check your servers list before applying again.
- **Cost guard.** `max_hourly_price` refuses an order whose hourly price is higher. A daily server is compared by its hourly price. An empty string `""` switches the limit off.
- **Waiting.** Create waits for `running` (`create_timeout_minutes`, 1 to 60, default 10). On timeout the server stays in state as tainted and the next apply replaces it. A snapshot waits for `available` (1 to 180 minutes, default 30).
- **Promo codes.** `promo_code` on `cloudvix_server` gives a discount on the first month of that server. It is sent only with the order: changing or removing it later does nothing to the server. A code works once per account, so remove it before you replace the server. `max_hourly_price` is compared with the price without the discount.
- **State is secret.** `user_data` is stored in state and can hold secrets. Do not commit state. The API key stays out of it when you pass it in the environment.

```gitignore
.terraform/
*.tfstate
*.tfstate.*
```

## Use a key that is already in your account

If your own SSH key is already uploaded, `cloudvix_ssh_key` refuses to add it again under another name. Read it instead and pass its id to the server; nothing is created or deleted for the key:

```terraform
data "cloudvix_ssh_key" "existing" {
  name = "my-laptop"
}

resource "cloudvix_server" "web" {
  name       = "web-1"
  location   = "DE"
  image      = "ubuntu-24.04"
  plan       = "cvx-core-2"
  ssh_key_id = data.cloudvix_ssh_key.existing.id
}
```

If the name and the public key are both the same, the resource adopts the key, and destroying the resource then removes it. Avoid `terraform import` for such a key unless Terraform should own it: `terraform destroy` would delete it. A private key is refused before anything is sent. Removing a key does not remove it from servers that already have it.

## Import what already exists

Servers and keys you made in the dashboard can be brought under Terraform. A snapshot takes the server id and the snapshot id. See the [Import](guides/import.html) guide for the caveats (a password-ordered server, `user_data` that cannot be read back).

```shell
terraform import cloudvix_ssh_key.me KEY_ID
terraform import cloudvix_server.web SERVER_ID
terraform import cloudvix_snapshot.before_upgrade SERVER_ID/SNAPSHOT_ID
```

## Errors you may meet

Titles are the provider's own. Details come from the API or from the check that failed. The longer list is the [Errors and limits](guides/errors-and-limits.html) guide.

- **Missing API key.** Neither `api_key` nor `CLOUDVIX_API_KEY` is set. Export the variable in the same terminal window you run Terraform in.
- **Server is more expensive than max_hourly_price.** The plan costs more per hour than your limit, and nothing was ordered. Choose a smaller plan or raise the limit. The check uses the price estimate before the order and the price of the created server after it.
- **This SSH key is already in your account.** The same key exists under another name. The message gives that name and id. Read it with the `cloudvix_ssh_key` data source, or give this resource the same name so it adopts the key.
- **Could not order the server**, and the detail says the order may have reached Cloudvix. The connection failed while ordering. Look at your servers list before you run apply again, or you could pay for two servers.
- **The promo code cannot be used.** The code was refused and nothing was ordered. Remove `promo_code` or use a code that works.
- **The server did not become ready in time.** The server stays in state as tainted and the next apply replaces it. For a slow order raise `create_timeout_minutes`, or write to support. `cloudvix_locations` reports `typical_minutes` and `slow_after_minutes` (after that many minutes without `running`, contact support).
- **The server could not be created.** The server failed and was cleaned up; nothing was charged.
- **403 `permission_denied`.** The key lacks the right the message names. Create a new key with that right and update `CLOUDVIX_API_KEY`.

## What Terraform cannot do here

These are decisions of the API and the account, not settings you can switch on:

- Move a server to a smaller plan in place: a smaller plan is a new server, so Terraform replaces it.
- Rename a server in place: a new name replaces it as well. Only `power_state` and an upgrade of `plan` change in place.
- Order monthly or yearly servers: they are paid by card in the dashboard. Their prices are still on `cloudvix_plans`.
- Log in with a root password: servers are ordered with an SSH key.
- Restore a server from a snapshot: Terraform creates and deletes snapshots. Restoring is done in the dashboard.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `api_key` (String, Sensitive) API key (`cvx_...`) created in the Cloudvix console. Can also be set with the `CLOUDVIX_API_KEY` environment variable. Prefer the environment variable so the key stays out of your files.
- `api_url` (String) API address. Default `https://api.cloudvix.com/v1`; also `CLOUDVIX_API_URL`. Must be https.
- `max_hourly_price` (String) Safety limit in euros: a server whose hourly price is higher is not ordered (checked with the price estimate before every order, and again against the price of the created server). A daily server is compared by its hourly price. Example `"0.05"`. An empty string `""` switches the limit off. Also `CLOUDVIX_MAX_HOURLY_PRICE`.
