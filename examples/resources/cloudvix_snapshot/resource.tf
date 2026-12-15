resource "cloudvix_snapshot" "before_upgrade" {
  server_id = cloudvix_server.web.id
  name      = "before-upgrade"
}
