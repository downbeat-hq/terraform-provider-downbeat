# Telegram chats are connected in the Downbeat interface; find one by name.
data "downbeat_channel" "telegram" {
  name = "Ops chat"
  kind = "telegram"
}

resource "downbeat_check" "backup" {
  name        = "nightly backup"
  cron        = "@daily"
  channel_ids = [data.downbeat_channel.telegram.id]
}
