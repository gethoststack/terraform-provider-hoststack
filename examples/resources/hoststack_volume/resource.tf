resource "hoststack_volume" "uploads" {
  service_id     = hoststack_service.web.id
  name           = "uploads"
  mount_path     = "/var/lib/shop/uploads"
  size_gb        = 20
  backup_enabled = true
}
