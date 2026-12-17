data "downbeat_me" "current" {}

output "acting_as" {
  value = "${data.downbeat_me.current.service_account} (${data.downbeat_me.current.role}) in ${data.downbeat_me.current.account}"
}
