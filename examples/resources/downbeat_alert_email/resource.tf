resource "downbeat_check" "backup" {
  name         = "nightly backup"
  cron         = "0 3 * * *"
  alert_emails = ["ops@example.com"]
}

# Alerts to ops@example.com, from any check, show the end of the job's output.
# Taken from the check, so that the check is made first.
resource "downbeat_alert_email" "ops" {
  email               = one(downbeat_check.backup.alert_emails)
  include_run_details = true
}

# The same for every address of two checks. One resource for each address, also
# when both checks alert it.
resource "downbeat_check" "invoices" {
  name         = "monthly invoices"
  cron         = "0 6 1 * *"
  alert_emails = ["finance@example.com", "dev@example.com"]
}

resource "downbeat_check" "reports" {
  name         = "weekly reports"
  cron         = "0 7 * * 1"
  alert_emails = ["finance@example.com"]
}

resource "downbeat_alert_email" "finance" {
  for_each = setunion(downbeat_check.invoices.alert_emails, downbeat_check.reports.alert_emails)

  email               = each.key
  include_run_details = true
}
