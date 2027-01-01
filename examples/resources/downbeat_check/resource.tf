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

# A long ETL job: alert if it goes 10 minutes without a ping while running,
# and count a success as a failure when it loaded too few rows or ran too
# long. The job reports values with its success ping:
#   curl -fsS "$PING_URL?metric=rows:$ROWS"
resource "downbeat_check" "etl" {
  name              = "warehouse ETL"
  cron              = "0 1 * * *"
  heartbeat_seconds = 600
  assertions = [
    { metric = "rows", op = ">", value = 0 },
    { metric = "duration", op = "<", value = 7200 },
  ]
}

# A tool that can only send email: each email to the check's email_address is
# a ping, and the keywords tell a failure by its subject. The address is null
# while Downbeat has ping by email switched off.
resource "downbeat_check" "nas" {
  name             = "NAS backup"
  interval_seconds = 86400
  email_keywords = {
    success = ["completed"]
    fail    = ["failed", "error"]
  }
}
