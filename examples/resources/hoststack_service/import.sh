# By numeric id or public id. Write-only values (registry_password, git_auth.token)
# are not read back; the first apply after an import records them.
terraform import hoststack_service.web 731
terraform import hoststack_service.web svc_abc123
