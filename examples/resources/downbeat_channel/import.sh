# Import a channel by its id. Downbeat never shows a channel's full address
# again, so the url in your configuration is taken as it is, and the
# signing secret stays empty.
terraform import downbeat_channel.slack 12
