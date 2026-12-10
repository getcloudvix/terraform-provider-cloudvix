resource "cloudvix_server" "web" {
  name       = "web-1"
  location   = "DE"
  image      = "ubuntu-24.04"
  plan       = "cvx-core-2"
  ssh_key_id = cloudvix_ssh_key.me.id
}

# Three servers from one resource block.
resource "cloudvix_server" "workers" {
  for_each   = toset(["a", "b", "c"])
  name       = "worker-${each.key}"
  location   = "DE"
  image      = "ubuntu-24.04"
  plan       = "cvx-core-2"
  ssh_key_id = cloudvix_ssh_key.me.id
}

output "web_ip" {
  value = cloudvix_server.web.ipv4
}
