variable "endpoint_key" {
  type      = string
  sensitive = true
}

resource "filefeed_webhook" "uploads" {
  name = "Uploads"
  url  = "https://example.com/filefeed"
  headers = {
    X-Api-Key = var.endpoint_key
  }
}

# Your endpoint checks the signature of each call with this secret.
output "signing_secret" {
  value     = filefeed_webhook.uploads.signing_secret
  sensitive = true
}
