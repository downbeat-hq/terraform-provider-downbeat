# Public as soon as it is made. A check without a label is shown with its own
# name.
resource "downbeat_status_page" "public" {
  slug        = "acme-jobs"
  title       = "Acme scheduled jobs"
  description = "Nightly exports and billing runs."
  checks = [
    { check_id = downbeat_check.invoices.id, label = "Invoices" },
    { check_id = downbeat_check.backup.id, label = "Backups" },
  ]
}

output "status_page" {
  value = downbeat_status_page.public.url
}
