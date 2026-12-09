data "hoststack_environment" "staging" {
  project_id = data.hoststack_project.shop.id
  name       = "staging"
}
