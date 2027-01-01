# A page where a person with no SFTP login sends files into a folder.
resource "filefeed_share_link" "invoices" {
  connection_id = filefeed_connection.acme.id
  type          = "upload"
  path          = "invoices"
  name          = "Send us your invoices"
  expires_at    = "2027-06-30T00:00:00Z"
}

# A page to download everything in the connection, with no end.
resource "filefeed_share_link" "all_files" {
  connection_id = filefeed_connection.acme.id
  type          = "share"
  never_expires = true
}

output "invoices_link" {
  value     = filefeed_share_link.invoices.url
  sensitive = true
}
