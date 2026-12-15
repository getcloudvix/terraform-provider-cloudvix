data "cloudvix_plans" "all" {}

output "plan_codes" {
  value = [for p in data.cloudvix_plans.all.plans : p.code]
}
