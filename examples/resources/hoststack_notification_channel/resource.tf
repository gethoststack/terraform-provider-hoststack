resource "hoststack_notification_channel" "ops" {
  name        = "ops"
  type        = "slack"
  webhook_url = var.slack_webhook_url
  events      = ["deploy.failed", "service.uptime_down", "database.backup_failed"]
}

variable "slack_webhook_url" {
  type      = string
  sensitive = true
}
