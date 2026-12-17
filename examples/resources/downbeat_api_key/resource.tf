resource "downbeat_service_account" "agent" {
  name = "kubernetes agent (prod)"
  role = "editor"
}

resource "downbeat_api_key" "agent" {
  service_account_id = downbeat_service_account.agent.id
  name               = "prod-eu cluster"
}

# For example, hand it to the Downbeat agent's Helm release.
output "agent_api_key" {
  value     = downbeat_api_key.agent.secret
  sensitive = true
}
