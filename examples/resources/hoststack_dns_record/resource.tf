resource "hoststack_dns_record" "www" {
  zone_id = hoststack_dns_zone.example.id
  type    = "CNAME"
  name    = "www"
  value   = hoststack_service.web.internal_url
}

resource "hoststack_dns_record" "mx" {
  zone_id  = hoststack_dns_zone.example.id
  type     = "MX"
  name     = "@"
  value    = "mail.example.com"
  priority = 10
  ttl      = 3600
}
