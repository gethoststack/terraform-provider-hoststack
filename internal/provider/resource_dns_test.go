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

// A local API cannot host zones: it has no PowerDNS behind it, and claiming a
// zone needs public DNS proof. The DNS resources are therefore exercised
// against this in-memory fake of /api/dns-zones, which follows the real
// routes, answer shapes and quirks (names stored relative to the zone and
// lower-cased, values trimmed, one TTL per record set, records only listed).

type fakeDNS struct {
	mu      sync.Mutex
	zones   map[string]*apiDNSZone
	records map[string][]*apiDNSRecord // by zone public id
	seq     int
	// allowed is the set of domains the team "controls".
	allowed map[string]bool
}

func newFakeDNS(t *testing.T, allowed ...string) *httptest.Server {
	f := &fakeDNS{zones: map[string]*apiDNSZone{}, records: map[string][]*apiDNSRecord{}, allowed: map[string]bool{}}
	for _, a := range allowed {
		f.allowed[a] = true
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeDNS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// api dns-zones <team> [zone] [records] [record]
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "dns-zones" || parts[2] != "1" {
		writeJSON(w, 404, map[string]string{"error": "not found: " + r.URL.Path})
		return
	}
	parts = parts[3:]
	var body struct {
		Domain   string  `json:"domain"`
		Type     string  `json:"type"`
		Name     string  `json:"name"`
		Value    string  `json:"value"`
		TTL      int64   `json:"ttl"`
		Priority *int64  `json:"priority"`
		Comment  *string `json:"comment"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	switch {
	case len(parts) == 0 && r.Method == "GET":
		zones := []*apiDNSZone{}
		for _, z := range f.zones {
			zones = append(zones, z)
		}
		writeJSON(w, 200, map[string]any{"zones": zones})
	case len(parts) == 0 && r.Method == "POST":
		if !f.allowed[body.Domain] {
			writeJSON(w, 403, map[string]any{"error": "You must prove control of this domain before HostStack can host its DNS. Publish the TXT record below at your current DNS provider, then try again.",
				"challenge": map[string]string{"name": body.Domain, "type": "TXT", "value": "hoststack-verify=abc"}})
			return
		}
		f.seq++
		z := &apiDNSZone{ID: int64(f.seq), PublicID: fmt.Sprintf("dnz_fake%d", f.seq), DomainName: body.Domain,
			NSRecords: []string{"ns1.hoststack.dev", "ns2.hoststack.dev"}, Status: "active", DelegationStatus: "unknown"}
		f.zones[z.PublicID] = z
		writeJSON(w, 201, map[string]any{"zone": z})
	case len(parts) == 1 && parts[0] == "claim-challenge":
		writeJSON(w, 200, map[string]any{"challenge": map[string]string{"name": r.URL.Query().Get("domain"), "type": "TXT", "value": "hoststack-verify=abc"}, "satisfied": false})
	default:
		z := f.zones[parts[0]]
		if z == nil {
			writeJSON(w, 404, map[string]string{"error": "Zone not found"})
			return
		}
		f.zoneRoute(w, r, z, parts[1:], body.Type, body.Name, body.Value, body.TTL, body.Priority, body.Comment)
	}
}

func (f *fakeDNS) zoneRoute(w http.ResponseWriter, r *http.Request, z *apiDNSZone, parts []string, typ, name, value string, ttl int64, prio *int64, comment *string) {
	recs := f.records[z.PublicID]
	upsert := func(rec *apiDNSRecord) {
		rec.Type, rec.Name, rec.Value = typ, normalizeRecordName(name, z.DomainName), strings.TrimSpace(value)
		rec.Priority, rec.Comment, rec.Status = prio, nil, "active"
		if comment != nil && *comment != "" {
			rec.Comment = comment
		}
		if ttl == 0 {
			ttl = 3600
		}
		rec.TTL = ttl
		// One TTL per record set.
		for _, o := range recs {
			if o != rec && o.Name == rec.Name && o.Type == rec.Type {
				o.TTL = ttl
			}
		}
	}
	switch {
	case len(parts) == 0 && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"zone": z})
	case len(parts) == 0 && r.Method == "DELETE":
		delete(f.zones, z.PublicID)
		delete(f.records, z.PublicID)
		writeJSON(w, 200, map[string]any{"success": true})
	case len(parts) == 1 && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"records": recs})
	case len(parts) == 1 && r.Method == "POST":
		f.seq++
		rec := &apiDNSRecord{PublicID: fmt.Sprintf("dnr_fake%d", f.seq)}
		// A new record adopts an existing record set's TTL, like the API.
		sibling := int64(0)
		for _, o := range recs {
			if o.Name == normalizeRecordName(name, z.DomainName) && o.Type == typ {
				sibling = o.TTL
			}
		}
		upsert(rec)
		if sibling != 0 {
			rec.TTL = sibling
		}
		f.records[z.PublicID] = append(recs, rec)
		writeJSON(w, 201, map[string]any{"record": rec})
	case len(parts) == 2:
		var rec *apiDNSRecord
		idx := -1
		for i, o := range recs {
			if o.PublicID == parts[1] {
				rec, idx = o, i
			}
		}
		if rec == nil {
			writeJSON(w, 404, map[string]string{"error": "Record not found"})
			return
		}
		switch r.Method {
		case "PUT":
			upsert(rec)
			writeJSON(w, 200, map[string]any{"record": rec})
		case "DELETE":
			f.records[z.PublicID] = append(recs[:idx], recs[idx+1:]...)
			writeJSON(w, 200, map[string]any{"success": true})
		default:
			writeJSON(w, 404, map[string]string{"error": "no route"})
		}
	default:
		writeJSON(w, 404, map[string]string{"error": "no route"})
	}
}

func fakeProvider(url string) string {
	return fmt.Sprintf(`
provider "hoststack" {
  endpoint = %q
  api_key  = "hs_test_fake"
  team_id  = "1"
}
`, url)
}

func dnsGone(url string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "hoststack_dns_zone" {
				continue
			}
			resp, err := http.Get(url + "/api/dns-zones/1/" + rs.Primary.ID)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != 404 {
				return fmt.Errorf("zone %s still exists (%d)", rs.Primary.ID, resp.StatusCode)
			}
		}
		return nil
	}
}

func dnsConfig(url, records string) string {
	return hcl(fakeProvider(url), `
resource "hoststack_dns_zone" "test" {
  domain = "tfacc.example"
}
`, records)
}

func TestAccDNSZoneAndRecords_fakeAPI(t *testing.T) {
	srv := newFakeDNS(t, "tfacc.example")
	const zone, www, mx = "hoststack_dns_zone.test", "hoststack_dns_record.www", "hoststack_dns_record.mx"
	records := func(wwwName, wwwValue string, ttl int, comment string) string {
		return fmt.Sprintf(`
resource "hoststack_dns_record" "www" {
  zone_id = hoststack_dns_zone.test.id
  type    = "A"
  name    = %q
  value   = %q
  ttl     = %d
  %s
}

resource "hoststack_dns_record" "mx" {
  zone_id  = hoststack_dns_zone.test.id
  type     = "MX"
  name     = "@"
  value    = "mail.tfacc.example"
  priority = 10
}

resource "hoststack_dns_record" "mx2" {
  zone_id  = hoststack_dns_zone.test.id
  type     = "MX"
  name     = "@"
  value    = "mail2.tfacc.example"
  priority = 20
}
`, wwwName, wwwValue, ttl, comment)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             dnsGone(srv.URL),
		Steps: []resource.TestStep{
			{
				Config: dnsConfig(srv.URL, `
resource "hoststack_dns_record" "bad" {
  zone_id = hoststack_dns_zone.test.id
  type    = "MX"
  name    = "@"
  value   = "mail.tfacc.example"
}`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`priority is required for MX records`),
			},
			{
				Config: dnsConfig(srv.URL, `
resource "hoststack_dns_record" "bad" {
  zone_id = hoststack_dns_zone.test.id
  type    = "CNAME"
  name    = "@"
  value   = "x.example.net"
}`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Use type = "ALIAS"`),
			},
			{
				// A full name in the zone is kept as written, not rewritten to "www".
				Config: dnsConfig(srv.URL, records("WWW.tfacc.example", " 203.0.113.10", 300, `comment = "web"`)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(zone, "id", regexp.MustCompile(`^dnz_`)),
					resource.TestCheckResourceAttr(zone, "nameservers.#", "2"),
					resource.TestCheckResourceAttr(zone, "status", "active"),
					resource.TestCheckResourceAttr(www, "name", "WWW.tfacc.example"),
					resource.TestCheckResourceAttr(www, "value", " 203.0.113.10"),
					resource.TestCheckResourceAttr(www, "fqdn", "www.tfacc.example"),
					resource.TestCheckResourceAttr(www, "ttl", "300"),
					resource.TestCheckResourceAttr(www, "comment", "web"),
					resource.TestMatchResourceAttr(www, "id", regexp.MustCompile(`^dnr_`)),
					resource.TestCheckResourceAttr(mx, "fqdn", "tfacc.example"),
					resource.TestCheckResourceAttr(mx, "priority", "10"),
					resource.TestCheckResourceAttr(mx, "ttl", "3600"),
				),
			},
			{ResourceName: zone, ImportState: true, ImportStateVerify: true},
			{ResourceName: zone, ImportState: true, ImportStateId: "tfacc.example", ImportStateVerify: true},
			{
				ResourceName: www, ImportState: true, ImportStateVerify: true,
				ImportStateIdFunc: importIDFromAttrs(www, "zone_id", "id"),
				// Imported records carry the API's spelling.
				ImportStateVerifyIgnore: []string{"name", "value"},
			},
			{ResourceName: mx, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importIDFromAttrs(mx, "zone_id", "id")},
			{
				Config: dnsConfig(srv.URL, records("app", "203.0.113.20", 600, "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(www, "name", "app"),
					resource.TestCheckResourceAttr(www, "fqdn", "app.tfacc.example"),
					resource.TestCheckResourceAttr(www, "value", "203.0.113.20"),
					resource.TestCheckResourceAttr(www, "ttl", "600"),
					resource.TestCheckNoResourceAttr(www, "comment"),
				),
			},
		},
	})
}

func TestAccDNSZone_fakeAPIClaimRefusalShowsRecord(t *testing.T) {
	srv := newFakeDNS(t) // controls nothing
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      dnsConfig(srv.URL, ""),
			ExpectError: regexp.MustCompile(`(?s)Publish this record.*tfacc\.example\s+TXT\s+"hoststack-verify=abc"`),
		}},
	})
}

// Against the real API: an unproven claim is refused with the TXT record to
// publish, read from the API's claim-challenge route.
func TestAccDNSZone_claimRefused(t *testing.T) {
	domain := testName("zone") + ".example"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      fmt.Sprintf("resource \"hoststack_dns_zone\" \"test\" {\n  domain = %q\n}\n", domain),
			ExpectError: regexp.MustCompile(`(?s)prove control.*Publish this record.*TXT\s+"hoststack-verify=[0-9a-f]+"`),
		}},
	})
}

// Two resources for the same record would share one row (the API returns the
// existing record for an exact duplicate), so the second is refused with the
// import command instead.
func TestAccDNSRecord_fakeAPIDuplicateRefused(t *testing.T) {
	srv := newFakeDNS(t, "tfacc.example")
	one := `
resource "hoststack_dns_record" "a" {
  zone_id = hoststack_dns_zone.test.id
  type    = "A"
  name    = "www"
  value   = "203.0.113.10"
}
`
	two := one + `
resource "hoststack_dns_record" "b" {
  zone_id    = hoststack_dns_zone.test.id
  type       = "A"
  name       = "WWW.tfacc.example"
  value      = "203.0.113.10"
  depends_on = [hoststack_dns_record.a]
}
`
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             dnsGone(srv.URL),
		Steps: []resource.TestStep{
			{Config: dnsConfig(srv.URL, one)},
			{
				Config:      dnsConfig(srv.URL, two),
				ExpectError: regexp.MustCompile(`(?s)DNS record already exists.*terraform import <address of this resource> dnz_\w+/dnr_\w+`),
			},
		},
	})
}
