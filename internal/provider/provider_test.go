package provider

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccProtoV6ProviderFactories runs the provider in-process for acceptance tests.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"hoststack": providerserver.NewProtocol6WithError(New("test")()),
}

// testAccPreCheck guards every acceptance test and every test helper that
// talks to an API. Acceptance tests create and destroy real objects, so they
// run only when TF_ACC is set, and never against production unless
// HOSTSTACK_ACC_ALLOW_PRODUCTION=1 says so explicitly: a HostStack dev box
// exports its own live HOSTSTACK_API_URL/HOSTSTACK_API_KEY, so "both are
// set" proves nothing about where the tests would land.
func testAccPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test: set TF_ACC=1 and point HOSTSTACK_API_URL at a test API (scripts/terraform-provider-acc.sh)")
	}
	if os.Getenv("HOSTSTACK_API_KEY") == "" {
		t.Fatal("HOSTSTACK_API_KEY must be set for acceptance tests")
	}
	raw := os.Getenv("HOSTSTACK_API_URL")
	if raw == "" {
		t.Fatal("HOSTSTACK_API_URL must be set for acceptance tests (refusing to default to production)")
	}
	if isProductionAPI(raw) && os.Getenv("HOSTSTACK_ACC_ALLOW_PRODUCTION") != "1" {
		t.Fatalf("HOSTSTACK_API_URL=%s is production; acceptance tests create and delete real objects. "+
			"Use a local API (scripts/terraform-provider-acc.sh) or set HOSTSTACK_ACC_ALLOW_PRODUCTION=1 with a scratch team's key.", raw)
	}
}

func isProductionAPI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return host == "hoststack.dev" || strings.HasSuffix(host, ".hoststack.dev")
}

// testName returns a unique, lowercase name for objects a test creates.
func testName(prefix string) string {
	return fmt.Sprintf("tfacc-%s-%d", prefix, time.Now().UnixNano()%1_000_000_000)
}

// hcl joins config fragments.
func hcl(parts ...string) string { return strings.Join(parts, "\n") }

// importIDFromAttrs builds a composite import id "a/b" from state attributes.
func importIDFromAttrs(name string, attrs ...string) func(*terraform.State) (string, error) {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return "", fmt.Errorf("%s not in state", name)
		}
		vals := make([]string, 0, len(attrs))
		for _, a := range attrs {
			vals = append(vals, rs.Primary.Attributes[a])
		}
		return strings.Join(vals, "/"), nil
	}
}
