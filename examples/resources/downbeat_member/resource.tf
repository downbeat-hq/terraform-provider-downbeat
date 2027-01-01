# Sends Sam an invite.
resource "downbeat_member" "sam" {
  email = "sam@example.com"
  role  = "editor"
}

# Alex is a member already, so they are imported. The plan shows whether that
# changes their role.
import {
  to = downbeat_member.alex
  id = "alex@example.com"
}

resource "downbeat_member" "alex" {
  email = "alex@example.com"
  role  = "admin"
}

# A whole team. Taking somebody out of the map removes them from the account.
resource "downbeat_member" "team" {
  for_each = {
    "kim@example.com"   = "editor"
    "robin@example.com" = "viewer"
  }

  email = each.key
  role  = each.value
}
