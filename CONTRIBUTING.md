# Work on the provider

You need Go (the version is in `go.mod`) and Terraform or OpenTofu.

```sh
go test ./...                # unit tests
TF_ACC=1 go test ./...       # also plan, apply and destroy, with the terraform on your PATH
go generate ./...            # writes docs/ again from the code, templates/ and examples/
```

The acceptance tests start a small copy of the FileFeed API in memory (`internal/standin`). They need no account and no network. With OpenTofu:

```sh
TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(which tofu) \
  TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_PROVIDER_HOST=registry.opentofu.org go test ./...
```

People at FileFeed also run them against a backend on their own machine:

```sh
export FILEFEED_ACC_BASE_URL=http://127.0.0.1:8080
export FILEFEED_ACC_API_KEY=...                      # a key of that backend
export FILEFEED_ACC_SFTP_ADDRESS=127.0.0.1:2022      # optional: also try real sign-ins
TF_ACC=1 go test ./internal/provider
```

The tests create and delete, so they refuse an address that is not on this machine. When the real API answers in another way than the stand-in, change the stand-in first and then the provider.

To try a build in a configuration of your own, use [`dev_overrides`](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers).

## Release

1. Write the version in `CHANGELOG.md` and merge it.
2. Put a tag `vX.Y.Z` on that commit of `main` and push the tag.

The workflow `release` tests the commit, builds the binaries, signs the checksums and makes the GitHub release. Both registries then find it by themselves. A release that is out is never changed: fix it with a new version.
