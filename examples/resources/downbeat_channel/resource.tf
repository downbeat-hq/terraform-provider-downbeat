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
