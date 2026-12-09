# The numeric channel id. The webhook URL is never read back; the first apply
# after an import records the configured one without replacing the channel.
terraform import hoststack_notification_channel.ops 17
