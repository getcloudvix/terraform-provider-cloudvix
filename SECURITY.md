# Security policy

Please report a vulnerability privately, not in a public issue: use GitHub's "Report a vulnerability" on the Security tab of this repository, or write to security@cloudvix.com. We answer within two working days.

Useful to include: provider version, a minimal configuration, and what you expected. Never send a real API key; revoke any key that may have leaked in the Cloudvix console.

The provider never logs your API key, talks only to https addresses, refuses redirects and has no telemetry. Releases are signed; verify `SHA256SUMS` with the `.sig` file and the key published on the Terraform Registry.
