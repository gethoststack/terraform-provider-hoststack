package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func domainConfig(serviceID, domain, extra string) string {
	return fmt.Sprintf(`
resource "hoststack_domain" "test" {
  service_id = %q
  domain     = %q
%s
}
`, serviceID, domain, extra)
}

func TestAccDomain(t *testing.T) {
	_, serviceID := testFixtureService(t)
	domain := testName("dom") + ".example.com"
	const res = "hoststack_domain.test"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_domain", func(d *ProviderData, a map[string]string) string {
			return d.teamPath("/api/domains/%s/%s", a["id"])
		}),
		Steps: []resource.TestStep{
			{
				Config:      domainConfig(serviceID, domain, `  behind_proxy = true`+"\n"+`  ssl_enabled = true`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`ssl_enabled conflicts with behind_proxy`),
			},
			{
				Config:      domainConfig(serviceID, "*."+domain, ""),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`no wildcards`),
			},
			{
				Config: domainConfig(serviceID, domain, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "domain", domain),
					resource.TestCheckResourceAttr(res, "service_id", serviceID),
					resource.TestCheckResourceAttr(res, "ssl_enabled", "true"),
					resource.TestCheckResourceAttr(res, "behind_proxy", "false"),
					resource.TestCheckResourceAttr(res, "trailing_slash", "keep"),
					resource.TestCheckResourceAttr(res, "is_primary", "false"),
					resource.TestCheckResourceAttr(res, "status", "pending"),
					resource.TestCheckResourceAttr(res, "cert_status", "none"),
					resource.TestCheckResourceAttr(res, "verification_record_name", "_hoststack-verify."+domain),
					resource.TestMatchResourceAttr(res, "verification_token", regexp.MustCompile(`^[0-9a-f]{16,}$`)),
					resource.TestMatchResourceAttr(res, "public_id", regexp.MustCompile(`^dom_`)),
					resource.TestCheckNoResourceAttr(res, "redirect_to"),
					resource.TestCheckNoResourceAttr(res, "path_prefix"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateVerify: true},
			{
				Config: domainConfig(serviceID, domain, `  behind_proxy   = true
  redirect_to    = "https://example.org/"
  trailing_slash = "strip"
  is_primary     = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "behind_proxy", "true"),
					resource.TestCheckResourceAttr(res, "ssl_enabled", "false"),
					// An unverified domain has no certificate either way.
					resource.TestCheckResourceAttr(res, "cert_status", "none"),
					resource.TestCheckResourceAttr(res, "redirect_to", "https://example.org/"),
					resource.TestCheckResourceAttr(res, "trailing_slash", "strip"),
					resource.TestCheckResourceAttr(res, "is_primary", "true"),
				),
			},
			{
				// Back off the proxy and drop the redirect: ssl returns to its default.
				Config: domainConfig(serviceID, domain, `  is_primary = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "behind_proxy", "false"),
					resource.TestCheckResourceAttr(res, "ssl_enabled", "true"),
					resource.TestCheckNoResourceAttr(res, "redirect_to"),
				),
			},
		},
	})
}

func TestAccDomain_pathPrefixAndProxyAtCreate(t *testing.T) {
	_, serviceID := testFixtureService(t)
	domain := testName("dompx") + ".example.com"
	const res = "hoststack_domain.test"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_domain", func(d *ProviderData, a map[string]string) string {
			return d.teamPath("/api/domains/%s/%s", a["id"])
		}),
		Steps: []resource.TestStep{
			{
				Config:      domainConfig(serviceID, domain, `  path_prefix = "/api/*"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`pathPrefix|path segment`),
			},
			{
				Config: domainConfig(serviceID, domain, `  path_prefix  = "/api"
  behind_proxy = true`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "path_prefix", "/api"),
					resource.TestCheckResourceAttr(res, "behind_proxy", "true"),
					resource.TestCheckResourceAttr(res, "ssl_enabled", "false"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateIdFunc: importIDFromAttrs(res, "public_id"), ImportStateVerify: true},
		},
	})
}
