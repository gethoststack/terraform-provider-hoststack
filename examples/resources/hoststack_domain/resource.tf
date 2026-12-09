resource "hoststack_domain" "www" {
  service_id = hoststack_service.web.id
  domain     = "www.example.com"
}

# Behind your own CDN: no certificate here, the CDN terminates TLS.
resource "hoststack_domain" "cdn" {
  service_id   = hoststack_service.web.id
  domain       = "shop.example.com"
  behind_proxy = true
}

# Redirect the apex to www.
resource "hoststack_domain" "apex" {
  service_id  = hoststack_service.web.id
  domain      = "example.com"
  redirect_to = "https://www.example.com"
}
