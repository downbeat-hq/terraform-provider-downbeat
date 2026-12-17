resource "downbeat_channel" "oncall" {
  kind = "slack"
  url  = var.slack_webhook_url
  name = "#oncall"
}

# A nightly job, in the time zone it runs in.
resource "downbeat_check" "backup" {
  name                = "nightly backup"
  cron                = "0 3 * * *"
  time_zone           = "Europe/Berlin"
  grace_seconds       = 900
  max_runtime_seconds = 3600
  alert_emails        = ["ops@example.com"]
  channel_ids         = [downbeat_channel.oncall.id]
}

# A worker that should check in every five minutes.
resource "downbeat_check" "queue_worker" {
  name             = "queue worker heartbeat"
  interval_seconds = 300
  channel_ids      = [downbeat_channel.oncall.id]
}

# Hand the ping URL to the job, e.g. as a secret in your CI or cluster.
output "backup_ping_url" {
  value     = downbeat_check.backup.ping_url
  sensitive = true
}
