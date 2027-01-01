package provider

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccDataSources(t *testing.T) {
	project, dbName := testName("dsproj"), testName("dsdb")
	base := hcl(projectConfig(project, "data sources"), fmt.Sprintf(`
resource "hoststack_environment" "staging" {
  project_id = hoststack_project.test.id
  name       = "staging"
  type       = "staging"
}

resource "hoststack_database" "test" {
  project_id = hoststack_project.test.id
  name       = %q
  engine     = "redis"
  plan       = "micro"
  # The test destroys it, and the default environment is Production.
  deletion_protection = false
}
`, dbName))
	lookups := `
data "hoststack_project" "by_name" {
  name = hoststack_project.test.name
}

data "hoststack_project" "by_id" {
  id = hoststack_project.test.id
}

data "hoststack_environment" "production" {
  project_id = hoststack_project.test.id
  name       = "Production"
}

data "hoststack_environment" "by_id" {
  project_id = hoststack_project.test.id
  id         = hoststack_environment.staging.id
}

data "hoststack_database" "by_name" {
  name       = hoststack_database.test.name
  project_id = hoststack_project.test.id
}

data "hoststack_database" "by_id" {
  id = hoststack_database.test.id
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "hoststack_project" "x" {}`,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?i)exactly one of these attributes must be configured`),
			},
			{
				Config: hcl(base, lookups),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.hoststack_project.by_name", "id", "hoststack_project.test", "id"),
					resource.TestCheckResourceAttrPair("data.hoststack_project.by_name", "public_id", "hoststack_project.test", "public_id"),
					resource.TestCheckResourceAttrPair("data.hoststack_project.by_name", "production_environment_id", "hoststack_project.test", "production_environment_id"),
					resource.TestCheckResourceAttr("data.hoststack_project.by_id", "description", "data sources"),
					resource.TestCheckResourceAttrPair("data.hoststack_project.by_id", "name", "hoststack_project.test", "name"),

					resource.TestCheckResourceAttrPair("data.hoststack_environment.production", "id", "hoststack_project.test", "production_environment_id"),
					resource.TestCheckResourceAttr("data.hoststack_environment.production", "is_default", "true"),
					resource.TestCheckResourceAttr("data.hoststack_environment.production", "type", "production"),
					resource.TestCheckResourceAttr("data.hoststack_environment.by_id", "name", "staging"),
					resource.TestCheckResourceAttrPair("data.hoststack_environment.by_id", "public_id", "hoststack_environment.staging", "public_id"),

					resource.TestCheckResourceAttrPair("data.hoststack_database.by_name", "id", "hoststack_database.test", "id"),
					resource.TestCheckResourceAttrPair("data.hoststack_database.by_name", "connection_url", "hoststack_database.test", "connection_url"),
					resource.TestCheckResourceAttr("data.hoststack_database.by_id", "engine", "redis"),
					resource.TestCheckResourceAttr("data.hoststack_database.by_id", "plan", "micro"),
					resource.TestCheckResourceAttrPair("data.hoststack_database.by_id", "project_id", "hoststack_project.test", "id"),
					resource.TestCheckResourceAttrPair("data.hoststack_database.by_id", "password", "hoststack_database.test", "password"),
					resource.TestCheckNoResourceAttr("data.hoststack_database.by_id", "machine_id"),
				),
			},
			{
				Config:      hcl(base, `data "hoststack_project" "x" { name = "tfacc-no-such-project-anywhere" }`),
				ExpectError: regexp.MustCompile(`no project named "tfacc-no-such-project-anywhere"`),
			},
			{
				Config: hcl(base, `data "hoststack_environment" "x" {
  project_id = hoststack_project.test.id
  name       = "nope"
}`),
				ExpectError: regexp.MustCompile(`has no environment with name "nope"`),
			},
			{
				Config:      hcl(base, `data "hoststack_database" "x" { name = "tfacc-no-such-db" }`),
				ExpectError: regexp.MustCompile(`no database named "tfacc-no-such-db"`),
			},
			// The destroy at the end runs against the last configuration.
			{Config: hcl(base, lookups)},
		},
	})
}

// The local API has no machines of its own: the lookup must fail clearly.
func TestAccMachineDataSource_notFound(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "hoststack_machine" "x" { name = "tfacc-desktop" }`,
				ExpectError: regexp.MustCompile(`no machine named "tfacc-desktop"`),
			},
			{
				Config:      `data "hoststack_machine" "x" { id = "987654" }`,
				ExpectError: regexp.MustCompile(`no machine with id 987654`),
			},
		},
	})
}

// A machine as GET /api/machines/:team returns it (toMachineDto).
const machinesJSON = `{"machines":[
 {"id":12,"hostname":"byo-t3-desktop","name":"desktop","status":"active","kind":"byo","infraProjectId":null,
  "firstParty":false,"enrolled":true,"totalMemoryMb":65536,"totalCpuCores":16,"memorySharePercent":75,
  "memoryShareMb":49152,"wholeMachineMemoryMb":41779,
  "gpu":{"path":"nvidia","vendor":"nvidia","name":null,"cuda":true,"usable":true,"problem":null},"gpuChecked":true,
  "lastHeartbeatAt":"2026-12-09T10:00:00.000Z","createdAt":"2026-10-01T00:00:00.000Z","agentBuild":"current",
  "agentVersion":"abc","targetAgentVersion":"abc","agentUpdateStuck":false,"agentUpdateError":null,
  "agentUpdateFailedAt":null,"agentUpdateFailures":0,"agentLastExit":null,"agentLastExitAt":null,
  "offsiteBackups":true,"cpuBurst":true,"workloads":{"devBoxes":1,"services":3,"databases":2}},
 {"id":13,"hostname":"byo-t3-nas","name":"nas","status":"provisioning","kind":"byo","enrolled":false,
  "totalMemoryMb":null,"totalCpuCores":null,"gpu":null,"gpuChecked":false,"lastHeartbeatAt":null,
  "agentBuild":"unknown","offsiteBackups":false,"workloads":{"devBoxes":0,"services":0,"databases":0}}
]}`

func TestMachineDecodeAndLookup(t *testing.T) {
	var out struct {
		Machines []apiMachine `json:"machines"`
	}
	if err := json.Unmarshal([]byte(machinesJSON), &out); err != nil {
		t.Fatal(err)
	}

	mc, err := findMachine(out.Machines, types.StringNull(), types.StringValue("Desktop"))
	if err != nil {
		t.Fatal(err)
	}
	var m machineModel
	setMachineModel(&m, mc)
	checks := map[string][2]string{
		"id":           {m.ID.ValueString(), "12"},
		"hostname":     {m.Hostname.ValueString(), "byo-t3-desktop"},
		"gpu_name":     {m.GPUName.ValueString(), "NVIDIA graphics card"},
		"agent_build":  {m.AgentBuild.ValueString(), "current"},
		"last_hb":      {m.LastHeartbeatAt.ValueString(), "2026-12-09T10:00:00.000Z"},
		"memory_share": {m.MemoryShareMB.String(), "49152"},
		"cores":        {m.TotalCPUCores.String(), "16"},
		"cpu_burst":    {m.CPUBurst.String(), "true"},
		"services":     {m.ServiceCount.String(), "3"},
		"databases":    {m.DatabaseCount.String(), "2"},
	}
	for k, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s = %q, want %q", k, v[0], v[1])
		}
	}

	// A machine that has not reported yet: nulls, not zeros.
	mc, err = findMachine(out.Machines, types.StringValue("13"), types.StringNull())
	if err != nil {
		t.Fatal(err)
	}
	setMachineModel(&m, mc)
	if !m.TotalMemoryMB.IsNull() || !m.GPUName.IsNull() || !m.LastHeartbeatAt.IsNull() || !m.MemorySharePercent.IsNull() {
		t.Errorf("unreported values should be null: %+v", m)
	}
	if m.CPUBurst.ValueBool() || m.Enrolled.ValueBool() {
		t.Errorf("cpu_burst/enrolled should be false")
	}

	// By internal hostname too.
	if mc, err = findMachine(out.Machines, types.StringNull(), types.StringValue("byo-t3-nas")); err != nil || mc.ID != 13 {
		t.Errorf("hostname lookup: %v, %v", mc, err)
	}
	// Not found names the machines that do exist.
	if _, err = findMachine(out.Machines, types.StringNull(), types.StringValue("laptop")); err == nil ||
		!strings.Contains(err.Error(), "desktop (id 12), nas (id 13)") {
		t.Errorf("not found error = %v", err)
	}
	if _, err = findMachine(nil, types.StringValue("5"), types.StringNull()); err == nil ||
		!strings.Contains(err.Error(), "has no machines of its own") {
		t.Errorf("empty list error = %v", err)
	}
}

func TestNormalizeRecordName(t *testing.T) {
	cases := map[string]string{
		"@": "@", "": "@", "example.com": "@", "Example.COM.": "@",
		"www": "www", "WWW.example.com": "www", "a.b.example.com.": "a.b",
		"*.dev": "*.dev", "mail.other.org": "mail.other.org",
	}
	for in, want := range cases {
		if got := normalizeRecordName(in, "example.com"); got != want {
			t.Errorf("normalizeRecordName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		sign int
	}{{"18", "17", 1}, {"8", "8.0", 0}, {"10.11", "11.4", -1}, {"9.7", "8.4", 1}, {"x", "1", 0}}
	for _, c := range cases {
		got := compareVersions(c.a, c.b)
		if (got > 0) != (c.sign > 0) || (got < 0) != (c.sign < 0) {
			t.Errorf("compareVersions(%q, %q) = %d, want sign %d", c.a, c.b, got, c.sign)
		}
	}
}
