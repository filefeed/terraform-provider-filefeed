# Terraform provider for FileFeed

Keep the SFTP logins of your clients in code. [FileFeed](https://www.filefeed.io) is hosted SFTP: each connection is one login with its own private folder. The provider works with Terraform and with OpenTofu.

```hcl
terraform {
  required_providers {
    filefeed = {
      source  = "filefeed/filefeed"
      version = "~> 0.1"
    }
  }
}

# The API key comes from the environment variable FILEFEED_API_KEY.
provider "filefeed" {}

resource "filefeed_connection" "acme" {
  name            = "Acme"
  ssh_public_keys = [file("${path.module}/keys/acme.pub")]
  ip_allowlist    = ["203.0.113.7"]
}
```

Your client signs in with `filefeed_connection.acme.username` at `filefeed_connection.acme.host`.

| Resource | What it is |
|---|---|
| [`filefeed_connection`](docs/resources/connection.md) | An SFTP login: SSH keys, a password, an IP allow list |
| [`filefeed_webhook`](docs/resources/webhook.md) | An endpoint of yours that FileFeed calls |
| [`filefeed_upload_subscription`](docs/resources/upload_subscription.md) | Calls a webhook when a file arrives |
| [`filefeed_share_link`](docs/resources/share_link.md) | A link to download files or to send them, for a person with no login |
| [`filefeed_forwarding_rule`](docs/resources/forwarding_rule.md) | Copies each new file to your S3 bucket or SFTP server |

| Data source | What it is |
|---|---|
| [`filefeed_account`](docs/data-sources/account.md) | SFTP host and port, the plan with its limits, what is in use |
| [`filefeed_connection`](docs/data-sources/connection.md) | A connection that exists, by name or id |

Start with [docs/index.md](docs/index.md): where the API key is, and how secrets stay out of the state.

## Check a release

Each release has a file `SHA256SUMS` and its signature, `SHA256SUMS.sig`. Terraform checks both when it installs the provider from the registry. To check them yourself, take the public key [signing-key.asc](signing-key.asc).

## Work on it

See [CONTRIBUTING.md](CONTRIBUTING.md). The license is [MIT](LICENSE).
