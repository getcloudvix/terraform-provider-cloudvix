---
page_title: "Quick start"
description: |-
  Install the Cloudvix provider, set an API key, and order one server.
---

# Quick start

The provider is `getcloudvix/cloudvix` for both Terraform and OpenTofu. Terraform downloads it from the Terraform Registry; OpenTofu downloads the same namespace from registry.opentofu.org. There is nothing else to install. The same steps are on [cloudvix.com/docs/terraform](https://cloudvix.com/docs/terraform).

## Install

```terraform
terraform {
  required_providers {
    cloudvix = {
      source  = "getcloudvix/cloudvix"
      version = "~> 0.1"
    }
  }
}
```

```shell
terraform init
```

If `init` cannot find the provider just after a new release, wait a few minutes and run it again.

## API key

Create one key per project in the Cloudvix console (API and MCP). It is shown once and its rights cannot be changed later. Set a server count and a monthly spend limit. The "CI / Terraform" preset fits most projects.

```shell
read -rs CLOUDVIX_API_KEY && export CLOUDVIX_API_KEY
```

Leave `api_key` out of the configuration. The provider never logs the key and refuses an `http://` address. `api_url` defaults to `https://api.cloudvix.com/v1` (`CLOUDVIX_API_URL`).

| Resource or data source | Key rights |
|---|---|
| `cloudvix_ssh_key` | `ssh_keys:write` |
| `cloudvix_server` | `servers:write`, `servers:power`, `servers:delete` (`servers:user_data` when `user_data` is set) |
| `cloudvix_snapshot` | `snapshots:write`; destroying also needs `snapshots:delete` and the key permission "Allow snapshot deletes" |
| data sources | `read` |

## One server

`max_hourly_price` is a limit in euros per hour. Before every order the provider asks for the price estimate and refuses a server that costs more; a daily server is compared by its hourly price. An empty string `""` switches the limit off (`CLOUDVIX_MAX_HOURLY_PRICE`).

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
terraform apply
```

Apply waits until the server is `running` (`create_timeout_minutes`, 1 to 60, default 10). If that takes longer, the server stays in state as tainted and the next apply replaces it. A server that fails to be created is cleaned up and nothing is charged.

`power_state` (`"running"` or `"stopped"`) changes in place, and so does a change of `plan` to a bigger one: the disk and address are kept, a running server restarts once, and there is no way back to a smaller plan. A stopped server is still billed. A smaller plan, or a change of `name`, `location`, `image`, `billing`, `ssh_key_id` or `user_data`, replaces the server, and the plan says so before you confirm.

`promo_code` is an optional promo code or a friend's invite code for a discount on the first month of the server. It is used only when the server is ordered; changing or removing it later does nothing to the server. A code works once per account, so remove it before you replace the server. A code that does not work refuses the order.

`user_data` is optional cloud-init (up to 12 KiB). It needs the key right `servers:user_data`, runs once as root at first boot, and is stored in state. Keep the state private:

```gitignore
.terraform/
*.tfstate
*.tfstate.*
```

Locations, images and plans come from data sources (`cloudvix_locations`, `cloudvix_images`, `cloudvix_plans`). Prices are strings in euros. Only hourly and daily billing can be ordered; monthly and yearly need a card payment in the dashboard.
