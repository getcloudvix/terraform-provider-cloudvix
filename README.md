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
