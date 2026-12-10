# terraform-provider-cloudvix
Terraform provider for Cloudvix VPS

Works with Terraform and OpenTofu. **Status: early development, not released yet.**

## Configure

```hcl
terraform {
  required_providers {
    cloudvix = { source = "getcloudvix/cloudvix" }
  }
}

# Key from the environment: export CLOUDVIX_API_KEY=cvx_...
provider "cloudvix" {}

data "cloudvix_locations" "all" {}
data "cloudvix_images" "all" {}
data "cloudvix_plans" "all" {}
```

Create a dedicated API key per project in the Cloudvix console (API and MCP) with only the rights the configuration needs, and set a server count and spend limit on it. The provider never logs the key. Plain `http://` addresses are refused.

## Develop

```bash
go test -race ./...
```

## Resources and data sources

| Name | Kind | Needs the key right |
|---|---|---|
| `cloudvix_ssh_key` | resource (import by id), data source (by id or name) | `ssh_keys:write` (data source: `read`) |
| `cloudvix_locations`, `cloudvix_images`, `cloudvix_plans` | data sources | `read` |

```hcl
resource "cloudvix_ssh_key" "me" {
  name       = "laptop"
  public_key = file("~/.ssh/id_ed25519.pub")
}
```

A private key is refused before anything is sent. If the same public key is already in your account under another name, apply stops and tells you to import it.
