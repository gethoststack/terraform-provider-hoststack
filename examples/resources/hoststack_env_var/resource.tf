resource "hoststack_env_var" "log_level" {
  service_id = hoststack_service.web.id
  key        = "LOG_LEVEL"
  value      = "info"
}

resource "hoststack_env_var" "stripe_key" {
  service_id = hoststack_service.web.id
  key        = "STRIPE_SECRET_KEY"
  value      = var.stripe_secret_key
  is_secret  = true
  target     = "runtime"
}

variable "stripe_secret_key" {
  type      = string
  sensitive = true
}
