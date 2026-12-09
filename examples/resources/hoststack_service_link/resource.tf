# Injects DATABASE_URL (and DATABASE_HOST, DATABASE_PORT, …) into the service.
resource "hoststack_service_link" "db" {
  service_id    = hoststack_service.web.id
  resource_type = "database"
  resource_id   = hoststack_database.main.id
  alias         = "DATABASE"
}
