resource "hoststack_database" "main" {
  project_id = hoststack_project.shop.id
  name       = "shop-db"
  engine     = "postgres"
  plan       = "standard"
}

output "database_url" {
  value     = hoststack_database.main.connection_url
  sensitive = true
}
