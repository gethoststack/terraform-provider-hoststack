resource "hoststack_uptime_check" "web" {
  service_id = hoststack_service.web.id
  path       = "/healthz"
}
