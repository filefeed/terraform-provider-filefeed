# A connection that was made in the dashboard.
data "filefeed_connection" "acme" {
  name = "Acme"
}

output "acme_username" {
  value = data.filefeed_connection.acme.username
}
