resource "hoststack_project" "shop" {
  name        = "shop"
  description = "Storefront and its API"
}

# Every project starts with a protected Production environment.
output "production_environment_id" {
  value = hoststack_project.shop.production_environment_id
}
