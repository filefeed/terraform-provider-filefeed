resource "filefeed_webhook" "uploads" {
  name = "Uploads"
  url  = "https://example.com/filefeed"
}

# Call the webhook for each file that arrives from one client.
resource "filefeed_upload_subscription" "acme" {
  webhook_id    = filefeed_webhook.uploads.id
  connection_id = filefeed_connection.acme.id
}
