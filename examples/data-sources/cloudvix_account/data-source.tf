data "cloudvix_account" "current" {}

output "server_limit" {
  value = data.cloudvix_account.current.server_limit
}
