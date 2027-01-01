# Renames the account of the provider's API key.
resource "downbeat_account" "main" {
  name = "Acme operations"
}

# Another account, with a key of its own.
provider "downbeat" {
  alias   = "staging"
  api_key = var.staging_api_key
}

resource "downbeat_account" "staging" {
  provider = downbeat.staging
  name     = "Acme staging"
}

variable "staging_api_key" {
  type      = string
  sensitive = true
}
