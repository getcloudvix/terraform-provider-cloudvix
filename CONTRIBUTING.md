# Contributing

Bug reports and pull requests are welcome.

1. Open an issue first for anything bigger than a small fix.
2. `go test -race ./...` must pass. Acceptance tests (`TF_ACC=1`) run against a test environment with a throwaway key; do not run them with a real production key.
3. Docs are generated: run `go generate ./...` and commit the result. Keep texts short and free of anything that is not supported yet.
4. Commits are small, with a clear title. Do not include keys, hostnames or customer data in code, tests or logs.

By contributing you agree that your work is licensed under the MIT license.
