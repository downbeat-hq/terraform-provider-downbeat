terraform {
  required_providers {
    downbeat = {
      source = "downbeat-hq/downbeat"
    }
  }
}

# Reads DOWNBEAT_API_KEY from the environment. Use an editor key to manage
# checks, channels, maintenance windows and status pages, an admin key to
# manage people, service accounts, keys and the account's name.
provider "downbeat" {}
