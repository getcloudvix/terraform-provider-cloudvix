# Contributing

Bug reports and pull requests are welcome.

1. Open an issue first for anything bigger than a small fix.
2. `go test -race ./...` must pass. Acceptance tests (`TF_ACC=1`) run against a test environment with a throwaway key and never with a production key.
3. Docs are generated: run `go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.22.0 generate --provider-name cloudvix` and commit the result.
4. No comments in code or workflow files. Names and tests carry the explanation.
5. Keep commits small with a clear title. Never include keys, hostnames or customer data.
6. Enable the commit message check: `git config core.hooksPath .githooks`.
7. Every pull request needs a `## Public review` section (Reviewer, Commit, `Findings: 0`) that names the latest commit. The `public-hygiene` check enforces it.

By contributing you agree that your work is licensed under the MIT license.
