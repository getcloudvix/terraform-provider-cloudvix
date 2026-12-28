---
page_title: "Import existing servers and keys"
description: |-
  Bring a server, SSH key or snapshot you already have under Terraform.
---

# Import existing servers and keys

Servers and keys you made in the dashboard can be brought under Terraform. Use the id of the object. A snapshot takes the server id and the snapshot id.

```shell
terraform import cloudvix_ssh_key.me KEY_ID
terraform import cloudvix_server.web SERVER_ID
terraform import cloudvix_snapshot.before_upgrade SERVER_ID/SNAPSHOT_ID
```

## SSH key

After importing a key, set `public_key` in the configuration: it is checked against the key's fingerprint (SHA-256, as `ssh-keygen -lf` shows it).

If the same public key is already in your account under another name, apply stops with **This SSH key is already in your account** and tells you the existing name and id. Read it with the data source instead of importing it, unless Terraform should own it: `terraform destroy` would delete an imported key.

```terraform
data "cloudvix_ssh_key" "existing" {
  name = "my-laptop"
}
```

If the name and the public key are both the same, the resource adopts the key, and destroying the resource then removes it. Removing a key does not remove it from servers that already have it. A private key is refused before anything is sent.

## Server

A server ordered with a password has no SSH key, so Terraform plans to replace it, because `ssh_key_id` is required.

`user_data` cannot be read back from the API. After an import, the value in your configuration is only recorded. Changing or removing it later replaces the server.

After the import, `power_state` and an upgrade of `plan` change in place. Any other change replaces the server. If you upgraded a server in the dashboard, set the new `plan` in your configuration first: an older, smaller value replaces the server.

## Snapshot

The import id is `<server id>/<snapshot id>`. A snapshot cannot be changed: a new name or another server replaces it. Destroying one needs `snapshots:delete` and the key permission "Allow snapshot deletes". Restoring a server from a snapshot is done in the dashboard, not with Terraform.
