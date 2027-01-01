# A login with an SSH key, open to one address and one range.
resource "filefeed_connection" "acme" {
  name            = "Acme"
  ssh_public_keys = [file("${path.module}/keys/acme.pub")]
  ip_allowlist    = ["203.0.113.7", "198.51.100.0/24"]

  lifecycle {
    prevent_destroy = true
  }
}

# A login with a password. The password is not stored in the state.
# To change it, set the new value and raise the number.
variable "globex_password" {
  type      = string
  ephemeral = true
}

resource "filefeed_connection" "globex" {
  name                = "Globex"
  password_wo         = var.globex_password
  password_wo_version = 1
}

# One login for each client in a map of names and public keys.
variable "clients" {
  type = map(string)
}

resource "filefeed_connection" "client" {
  for_each        = var.clients
  name            = each.key
  ssh_public_keys = [each.value]
}
