variable "s3_access_key_id" {
  type = string
}

variable "s3_secret" {
  type      = string
  ephemeral = true
}

# Copy each new file of a client to your own bucket.
resource "filefeed_forwarding_rule" "to_s3" {
  name          = "Acme to the data lake"
  connection_id = filefeed_connection.acme.id

  s3 = {
    bucket                       = "acme-data-lake"
    region                       = "eu-central-1"
    prefix                       = "filefeed/acme"
    access_key_id                = var.s3_access_key_id
    secret_access_key_wo         = var.s3_secret
    secret_access_key_wo_version = 1
  }
}

variable "sftp_password" {
  type      = string
  ephemeral = true
}

# Copy only the files in one folder, to an SFTP server of yours.
resource "filefeed_forwarding_rule" "to_sftp" {
  name          = "Acme invoices to the ERP"
  connection_id = filefeed_connection.acme.id
  path_prefix   = "invoices/"

  sftp = {
    host                   = "sftp.example.com"
    username               = "filefeed"
    remote_dir             = "/inbox"
    password_wo            = var.sftp_password
    credentials_wo_version = 1
  }
}
