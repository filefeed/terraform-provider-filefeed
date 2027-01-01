data "filefeed_account" "this" {}

output "sftp_address" {
  value = "${data.filefeed_account.this.sftp_host}:${data.filefeed_account.this.sftp_port}"
}

output "connections_in_use" {
  value = data.filefeed_account.this.usage.connections
}
