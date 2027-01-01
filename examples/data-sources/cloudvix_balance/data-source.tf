data "cloudvix_balance" "current" {}

output "balance_days_left" {
  value = data.cloudvix_balance.current.days_left
}
