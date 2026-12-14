package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// An in-memory fake of /api/verified-domains/:teamId, following the real
// routes and answer shapes (verified-domain.controller.ts). Nothing here
// talks to a real API: the provider block points at the fake, and the
// HOSTSTACK_* variables a dev box exports are cleared for the test.

type fakeVerifiedDomains struct {
	mu   sync.Mutex
	rows map[string]map[string]any
	seq  int
	// ssoOn is a domain the team's SSO rests on: DELETE answers 409, as the API does.
	ssoOn string
	// calls records "<METHOD> <path>" for each request.
	calls []string
}

func newFakeVerifiedDomains(t *testing.T) (*fakeVerifiedDomains, *httptest.Server) {
	t.Helper()
	t.Setenv("HOSTSTACK_API_URL", "")
	t.Setenv("HOSTSTACK_API_KEY", "")
	t.Setenv("HOSTSTACK_TEAM_ID", "")
	f := &fakeVerifiedDomains{rows: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeVerifiedDomains) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// api verified-domains <team> [id]
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "verified-domains" || parts[2] != "1" {
		writeJSON(w, 404, map[string]string{"error": "not found: " + r.URL.Path})
		return
	}
	parts = parts[3:]
	switch {
	case len(parts) == 0 && r.Method == "POST":
		var body struct {
			Domain string `json:"domain"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, row := range f.rows {
			if row["domain"] == body.Domain {
				writeJSON(w, 409, map[string]string{"error": body.Domain + " is already on this team's list"})
				return
			}
		}
		f.seq++
		id := fmt.Sprintf("vdm_fake%d", f.seq)
		row := map[string]any{
			"id":     id,
			"domain": body.Domain,
			"status": "pending",
			"record": map[string]string{
				"type":  "TXT",
				"name":  "_hoststack-domain." + body.Domain,
				"value": "hoststack-domain-verification=" + strings.Repeat(fmt.Sprint(f.seq%10), 64),
			},
			"verifiedAt":    nil,
			"lastSeenAt":    nil,
			"lastCheckedAt": nil,
			"lapsedAt":      nil,
			"createdAt":     "2026-12-14T10:00:00.000Z",
		}
		f.rows[id] = row
		writeJSON(w, 201, map[string]any{"verifiedDomain": row})
	case len(parts) == 1:
		row := f.rows[parts[0]]
		if row == nil {
			writeJSON(w, 404, map[string]string{"error": "Verified domain not found"})
			return
		}
		switch r.Method {
		case "GET":
			writeJSON(w, 200, map[string]any{"verifiedDomain": row})
		case "DELETE":
			if row["domain"] == f.ssoOn {
				writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("SSO sign-in for %s was verified through %s.", f.ssoOn, f.ssoOn)})
				return
			}
			delete(f.rows, parts[0])
			writeJSON(w, 200, map[string]any{"success": true})
		default:
			writeJSON(w, 404, map[string]string{"error": "no route"})
		}
	default:
		writeJSON(w, 404, map[string]string{"error": "no route"})
	}
}

// markVerified flips a row the way the 5-minute poller would.
func (f *fakeVerifiedDomains) markVerified(domain string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row["domain"] == domain {
			row["status"] = "verified"
			row["verifiedAt"] = "2026-12-14T10:05:00.000Z"
		}
	}
}

// dropAll deletes every row behind Terraform's back.
func (f *fakeVerifiedDomains) dropAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = map[string]map[string]any{}
}

func (f *fakeVerifiedDomains) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rows)
}

func verifiedDomainConfig(url, domain string) string {
	return hcl(fakeProvider(url), fmt.Sprintf(`
resource "hoststack_verified_domain" "test" {
  domain = %q
}
`, domain))
}

func verifiedDomainsGone(f *fakeVerifiedDomains) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.count(); n != 0 {
			return fmt.Errorf("%d verified domain(s) left after destroy", n)
		}
		return nil
	}
}

func TestAccVerifiedDomain_fakeAPI(t *testing.T) {
	f, srv := newFakeVerifiedDomains(t)
	const res = "hoststack_verified_domain.test"
	var firstID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             verifiedDomainsGone(f),
		Steps: []resource.TestStep{
			{
				Config:      verifiedDomainConfig(srv.URL, "Example.com"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`lower-case domain name`),
			},
			{
				Config:      verifiedDomainConfig(srv.URL, "*.example.com"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`no wildcard`),
			},
			{
				Config: verifiedDomainConfig(srv.URL, "example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(res, "id", regexp.MustCompile(`^vdm_`)),
					resource.TestCheckResourceAttr(res, "domain", "example.com"),
					resource.TestCheckResourceAttr(res, "status", "pending"),
					resource.TestCheckResourceAttr(res, "record_name", "_hoststack-domain.example.com"),
					resource.TestMatchResourceAttr(res, "record_value", regexp.MustCompile(`^hoststack-domain-verification=[0-9a-f]{64}$`)),
					resource.TestCheckNoResourceAttr(res, "verified_at"),
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources[res].Primary.ID
						return nil
					},
				),
			},
			{
				// The poller verifies it outside Terraform: a refresh picks it up, with no diff.
				PreConfig: func() { f.markVerified("example.com") },
				Config:    verifiedDomainConfig(srv.URL, "example.com"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "status", "verified"),
					resource.TestCheckResourceAttr(res, "verified_at", "2026-12-14T10:05:00.000Z"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateVerify: true},
			{
				// Changing the domain replaces it.
				Config: verifiedDomainConfig(srv.URL, "example.org"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "domain", "example.org"),
					resource.TestCheckResourceAttr(res, "record_name", "_hoststack-domain.example.org"),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources[res].Primary.ID; id == firstID {
							return fmt.Errorf("domain change kept id %s; want a replacement", id)
						}
						if n := f.count(); n != 1 {
							return fmt.Errorf("%d rows after replace; want 1", n)
						}
						return nil
					},
				),
			},
			{
				// Deleted outside Terraform: Read drops it and the plan creates it again.
				PreConfig:          func() { f.dropAll() },
				Config:             verifiedDomainConfig(srv.URL, "example.org"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccVerifiedDomain_fakeAPIDeleteRefusedForSSO(t *testing.T) {
	f, srv := newFakeVerifiedDomains(t)
	f.ssoOn = "sso.example"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: verifiedDomainConfig(srv.URL, "sso.example")},
			{
				Config:      verifiedDomainConfig(srv.URL, "sso.example"),
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Failed to delete verified domain.*SSO\s+sign-in`),
			},
			{
				// Let the framework's final destroy succeed.
				PreConfig: func() {
					f.mu.Lock()
					f.ssoOn = ""
					f.mu.Unlock()
				},
				Config: verifiedDomainConfig(srv.URL, "sso.example"),
			},
		},
	})
}
