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
