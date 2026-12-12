# Changelog

## Unreleased

- Plan: `ipv4`, `ipv6`, `hostname`, `hostname_status` and the prices no longer show as changing when only `power_state` changes.
- Error for an SSH key that is already in the account now points to the `cloudvix_ssh_key` data source instead of `terraform import`.

## 0.1.0 (2026-12-11)

- Provider with `cloudvix_ssh_key`, `cloudvix_server` and `cloudvix_snapshot` resources, the `cloudvix_ssh_key` data source, and `cloudvix_locations`, `cloudvix_images`, `cloudvix_plans` data sources.
- Safety: `max_hourly_price`, idempotent orders, paced waiting, failed orders cleaned up.
