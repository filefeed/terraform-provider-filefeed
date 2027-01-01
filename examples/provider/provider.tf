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

# One SFTP login for one client. The client gets host, port and username.
resource "filefeed_connection" "acme" {
  name            = "Acme"
  ssh_public_keys = [file("${path.module}/keys/acme.pub")]
}

output "acme_login" {
  value = "sftp -P ${filefeed_connection.acme.port} ${filefeed_connection.acme.username}@${filefeed_connection.acme.host}"
}
