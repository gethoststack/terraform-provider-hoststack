resource "hoststack_dns_zone" "example" {
  domain = "example.com"
}

# Point the domain's nameservers at these.
output "nameservers" {
  value = hoststack_dns_zone.example.nameservers
}
