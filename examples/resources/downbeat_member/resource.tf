# Sends Sam an invite, unless they are a member already.
resource "downbeat_member" "sam" {
  email = "sam@example.com"
  role  = "editor"
}

# A whole team. Taking somebody out of the map removes them from the account.
resource "downbeat_member" "team" {
  for_each = {
    "alex@example.com" = "admin"
    "kim@example.com"  = "viewer"
  }

  email = each.key
  role  = each.value
}
