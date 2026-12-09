# A web service built from a connected GitHub repository.
resource "hoststack_service" "web" {
  project_id    = hoststack_project.shop.id
  name          = "web"
  type          = "web_service"
  plan          = "standard"
  github_repo   = "acme/shop"
  branch        = "main"
  build_command = "npm run build"
  start_command = "npm start"

  health_check_path = "/healthz"
  min_instances     = 2
  max_instances     = 4
  waf_mode          = "block"
}

# A worker from a prebuilt image in a private registry, in staging.
resource "hoststack_service" "worker" {
  project_id        = hoststack_project.shop.id
  environment_id    = hoststack_environment.staging.id
  name              = "worker"
  type              = "worker"
  docker_image      = "ghcr.io/acme/shop-worker:1.4.2"
  registry_username = "acme-bot"
  registry_password = var.ghcr_token
}

# A nightly job on one of your own machines.
data "hoststack_machine" "office" {
  name = "office-server"
}

resource "hoststack_service" "report" {
  project_id    = hoststack_project.shop.id
  name          = "nightly-report"
  type          = "cron_job"
  github_repo   = "acme/shop"
  start_command = "node scripts/report.js"
  cron_schedule = "0 3 * * *"
  machine_id    = data.hoststack_machine.office.id
  cpu_burst     = "allow"
}

variable "ghcr_token" {
  type      = string
  sensitive = true
}
