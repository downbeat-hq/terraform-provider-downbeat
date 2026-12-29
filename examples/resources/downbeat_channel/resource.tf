resource "downbeat_channel" "slack" {
  kind = "slack"
  url  = var.slack_webhook_url # https://hooks.slack.com/services/...
  name = "#ops-alerts"
}

resource "downbeat_channel" "webhook" {
  kind = "webhook"
  url  = "https://example.com/hooks/downbeat"
  name = "incident bridge"
}

# Give the receiver the secret to verify Downbeat-Signature with.
output "webhook_signing_secret" {
  value     = downbeat_channel.webhook.signing_secret
  sensitive = true
}

resource "downbeat_channel" "ntfy" {
  kind = "ntfy"
  url  = "https://ntfy.sh/acme-backups"
}

# Alerts here also carry the link to the run and the end of its output. That
# text can hold passwords or customer data: switch it on only where every
# reader may see it.
resource "downbeat_channel" "backup_team" {
  kind                = "slack"
  url                 = var.backup_team_webhook_url
  name                = "#backup-team"
  include_run_details = true
}

resource "downbeat_channel" "pushover" {
  kind     = "pushover"
  user_key = var.pushover_user_key
  token    = var.pushover_app_token # if the Downbeat server has no Pushover app of its own
}
