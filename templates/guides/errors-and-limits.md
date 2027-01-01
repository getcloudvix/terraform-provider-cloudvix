---
page_title: "Errors and limits"
description: |-
  Errors the Cloudvix provider raises, and what Terraform cannot do.
---

# Errors and limits

The titles below are the provider's own. The detail is the API message or the check that failed. The same list is on [cloudvix.com/docs/terraform](https://cloudvix.com/docs/terraform).

## Errors

**Missing API key.** Neither `api_key` nor `CLOUDVIX_API_KEY` is set. Export the variable in the same terminal window you run Terraform in. The provider refuses an `http://` address.

**Invalid max_hourly_price.** The value is not a positive amount in euros (for example `"0.05"`). An empty string `""` is valid and switches the limit off. A daily server is compared by its hourly price. The check runs on the price estimate before the order and on the price of the created server. Above the limit, the error is **Server is more expensive than max_hourly_price** and nothing is left ordered.

**This SSH key is already in your account.** The same key exists under another name. The message gives that name and id. Read it with `data "cloudvix_ssh_key"`, or give the resource the same name so it adopts the key. Avoid `terraform import` unless Terraform should own the key.

**Could not order the server.** When the connection fails while ordering, the detail says the order may have reached Cloudvix. Look at your servers list before you run apply again, or you could pay for two servers. Orders carry an `Idempotency-Key`, so a retry of the same order does not create a second server; a new apply after you dismiss the error can.

**The promo code cannot be used.** The API refused `promo_code`: `promo_invalid` (unknown, switched off or not usable for this account), `promo_used`, `promo_expired` or `promo_disabled`. Nothing is ordered, and a server that would have been replaced is not destroyed when the plan finds this out. Remove `promo_code` and apply again to order at the normal price. A code works once per account: do not put one code on several servers, and remove it before you replace a server (`-replace` and a tainted server are not checked in advance).

**The server did not become ready in time.** The server stays in state as tainted and the next apply replaces it. Raise `create_timeout_minutes` (1 to 60, default 10), or write to support. `cloudvix_locations` includes `typical_minutes` and `slow_after_minutes`.

**The server could not be created.** The server failed. It is cleaned up and nothing is charged.

**The snapshot did not become available in time.** Raise the snapshot `create_timeout_minutes` (1 to 180, default 30).

**403 `permission_denied`.** The provider returns the API status and code. The message names the missing right. Rights cannot be added to an existing key: create a new key and update `CLOUDVIX_API_KEY`.

| Resource or data source | Key rights |
|---|---|
| `cloudvix_ssh_key` | `ssh_keys:write` |
| `cloudvix_server` | `servers:write`, `servers:power`, `servers:delete` (`servers:user_data` when `user_data` is set) |
| `cloudvix_snapshot` | `snapshots:write`; destroying also needs `snapshots:delete` and the key permission "Allow snapshot deletes" |
| `cloudvix_balance` | `billing:read` (not part of the "CI / Terraform" preset) |
| other data sources | `read` |

## What Terraform cannot do here

- Move a server to a smaller plan in place. A smaller `plan` replaces the server, and the plan output warns before you confirm. A bigger `plan` upgrades it in place (not for Windows).
- Rename a server in place. A new `name` replaces it. Only `power_state` (`running` or `stopped`) and an upgrade of `plan` change in place. A stopped server is still billed.
- Order monthly or yearly servers. They are paid by card in the dashboard. `cloudvix_plans` still shows `price_monthly` and `price_yearly`. Terraform orders `hourly` (default) and `daily` from your balance. Prices are strings in euros.
- Log in with a root password. Servers are ordered with an SSH key. A private key is refused before anything is sent.
- Restore a server from a snapshot. Terraform creates and deletes snapshots. Restoring is done in the dashboard.

`user_data` is stored in state. Treat the state file like a password: do not commit it.
