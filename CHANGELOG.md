# Changelog

## 0.2.0

- `filefeed_share_link`: `expires_at`, `never_expires`, `max_uses` and the password change in place, and the `url` stays the same. Before, each of these changes made a new link. A link that has expired, is used up or is locked can work again this way.
- `filefeed_share_link`: a change of the end or of the use limit in the dashboard shows in the plan, and so does a password that was removed there. When the configuration says nothing about the end, only `ends_at` shows it, as before.

A higher `password_wo_version` or another `max_uses` gives no new `url` any more, and the uses so far still count. For a new link, run `terraform apply -replace=filefeed_share_link.NAME`.

After you upgrade, run `terraform plan` first. It now shows what somebody changed in the dashboard, and the apply takes that back. To keep it, write it into the configuration. Do that after the upgrade: with 0.1.0 the same change makes a new link.

## 0.1.0

The first version.

- Resources: `filefeed_connection`, `filefeed_webhook`, `filefeed_upload_subscription`, `filefeed_share_link`, `filefeed_forwarding_rule`.
- Data sources: `filefeed_account`, `filefeed_connection`.
