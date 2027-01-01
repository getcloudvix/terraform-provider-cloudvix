# Changelog

## Unreleased

- `cloudvix_server`: new optional `promo_code`, a discount on the first month of the server. It is sent only when the server is ordered; changing or removing it later does not touch the server. A refused code orders nothing, and a replacement is stopped at plan time when the code no longer works.
- New data source `cloudvix_account`: the account behind the API key, with its server limit (key right `read`).
- New data source `cloudvix_balance`: the prepaid balance, how long it lasts and whether auto top-up is on (key right `billing:read`).

## 0.1.4 (2027-01-01)

- `cloudvix_server`: changing `plan` to a bigger plan upgrades the server in place, with its disk and address kept. A smaller plan still replaces the server, now with a warning.

## 0.1.3 (2026-12-15)

- Changing only the comment of a public key no longer replaces the SSH key (and the servers that use it).
- Documentation and wording cleanup.

## 0.1.2 (2026-12-15)

- Registry docs: quick start, import, errors and limits (index and guides), and the missing schema descriptions for locations, images, plans and the SSH key data source.

## 0.1.1 (2026-12-12)

- Plan: `ipv4`, `hostname` and the prices no longer show as changing when only `power_state` changes.
- Error for an SSH key that is already in the account now points to the `cloudvix_ssh_key` data source instead of `terraform import`.

## 0.1.0 (2026-12-11)

- Provider with `cloudvix_ssh_key`, `cloudvix_server` and `cloudvix_snapshot` resources, the `cloudvix_ssh_key` data source, and `cloudvix_locations`, `cloudvix_images`, `cloudvix_plans` data sources.
- Safety: `max_hourly_price`, idempotent orders, paced waiting, failed orders cleaned up.
