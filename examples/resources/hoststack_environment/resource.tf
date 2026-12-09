resource "hoststack_environment" "staging" {
  project_id = hoststack_project.shop.id
  name       = "staging"
  type       = "staging"
}
