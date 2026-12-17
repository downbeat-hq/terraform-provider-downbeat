terraform {
  required_providers {
    downbeat = {
      source = "downbeat-hq/downbeat"
    }
  }
}

# Reads DOWNBEAT_API_KEY from the environment. Use an editor key to manage
# checks and channels, an admin key to manage service accounts and keys.
provider "downbeat" {}
