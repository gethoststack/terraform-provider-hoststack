# Prove the team controls example.com. Publish the TXT record it returns at the
# domain's DNS provider; HostStack picks it up within 5 minutes. While verified,
# custom domains at or under example.com verify at once, the team's SSO email
# domain under it can verify through it, and other teams cannot attach names
# under it.
resource "hoststack_verified_domain" "example" {
  domain = "example.com"
}

# The DNS is elsewhere: create the record with that provider's own resource.
# Any provider works; Cloudflare (provider v5) shown here.
resource "cloudflare_dns_record" "hoststack_verification" {
  zone_id = var.cloudflare_zone_id
  name    = hoststack_verified_domain.example.record_name
  type    = "TXT"
  content = "\"${hoststack_verified_domain.example.record_value}\""
  ttl     = 300
}

# Or print the record and add it by hand at the DNS provider.
output "verification_record" {
  value = "${hoststack_verified_domain.example.record_name} TXT ${hoststack_verified_domain.example.record_value}"
}

# The zone is on HostStack DNS: create the record here. The name is relative to
# the zone, so a full name inside it works as well.
resource "hoststack_verified_domain" "hosted" {
  domain = "example.net"
}

resource "hoststack_dns_record" "hosted_verification" {
  zone_id = hoststack_dns_zone.example_net.id
  type    = "TXT"
  name    = hoststack_verified_domain.hosted.record_name
  value   = hoststack_verified_domain.hosted.record_value
}

# Keep the record as long as the resource exists: a verified domain whose
# record has been gone for 72 hours lapses.
