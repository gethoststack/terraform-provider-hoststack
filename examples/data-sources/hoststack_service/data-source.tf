data "hoststack_service" "api" {
  project_id = data.hoststack_project.shop.id
  name       = "api"
}
