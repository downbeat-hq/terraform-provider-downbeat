# A check the Kubernetes agent made for a CronJob.
data "downbeat_check" "invoices" {
  name = "billing/invoice-run"
}

output "invoice_check_status" {
  value = data.downbeat_check.invoices.status
}
