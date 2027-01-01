package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func databaseConfig(project, name, extra string) string {
	return hcl(projectConfig(project, "database test"), fmt.Sprintf(`
resource "hoststack_database" "test" {
  project_id = hoststack_project.test.id
  name       = %q
  engine     = "postgres"
%s
}
`, name, extra))
}

func databaseGone(t *testing.T) resource.TestCheckFunc {
	return checkGone(t, "hoststack_database", func(d *ProviderData, a map[string]string) string {
		return d.teamPath("/api/databases/%s/%s", a["id"])
	})
}

func TestAccDatabase(t *testing.T) {
	project, name := testName("dbproj"), testName("db")
	const res = "hoststack_database.test"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             databaseGone(t),
		Steps: []resource.TestStep{
			{
				Config: databaseConfig(project, name, "  deletion_protection = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "name", name),
					resource.TestCheckResourceAttr(res, "plan", "starter"),
					resource.TestCheckResourceAttr(res, "region", "eu-central-1"),
					resource.TestCheckResourceAttr(res, "status", "available"),
					resource.TestCheckResourceAttr(res, "disk_size_gb", "5"),
					resource.TestCheckResourceAttr(res, "postgis", "false"),
					resource.TestCheckResourceAttr(res, "external_access_enabled", "false"),
					resource.TestCheckNoResourceAttr(res, "machine_id"),
					resource.TestCheckResourceAttrPair(res, "environment_id", "hoststack_project.test", "production_environment_id"),
					resource.TestMatchResourceAttr(res, "version", regexp.MustCompile(`^[0-9]+$`)),
					resource.TestMatchResourceAttr(res, "public_id", regexp.MustCompile(`^db_`)),
					resource.TestMatchResourceAttr(res, "connection_url", regexp.MustCompile(`^postgresql://`)),
					resource.TestCheckResourceAttrSet(res, "password"),
					resource.TestCheckResourceAttrSet(res, "host"),
					resource.TestCheckResourceAttr(res, "port", "5432"),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Import by public id resolves to the same database.
				ResourceName:      res,
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs(res, "public_id"),
				ImportStateVerify: true,
			},
			{
				Config: databaseConfig(project, name+"-renamed", `  plan = "standard"
  disk_size_gb = 25`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "name", name+"-renamed"),
					resource.TestCheckResourceAttr(res, "plan", "standard"),
					resource.TestCheckResourceAttr(res, "disk_size_gb", "25"),
					resource.TestCheckResourceAttr(res, "memory_mb", "1024"),
				),
			},
			{
				// Back to a smaller plan without a disk size: the disk keeps its size.
				Config: databaseConfig(project, name+"-renamed", `  plan = "starter"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "plan", "starter"),
					resource.TestCheckResourceAttr(res, "disk_size_gb", "25"),
				),
			},
			{
				Config:      databaseConfig(project, name+"-renamed", `  disk_size_gb = 10`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Disks cannot shrink`),
			},
			{
				Config:      databaseConfig(project, name+"-renamed", `  plan = "pro"`+"\n"+`  disk_size_gb = 30`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`plan "pro" includes 40 GB`),
			},
			{
				Config:      databaseConfig(project, name+"-renamed", `  version = "15"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Databases cannot be downgraded`),
			},
			{
				Config:      databaseConfig(project, name+"-renamed", `  pgvector = true`+"\n"+`  postgis = true`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Choose PostGIS or pgvector`),
			},
			{
				// An upgrade needs a running container, which a local API never
				// starts: this proves the upgrade call is made and its refusal
				// surfaces, and that the database stays on its version.
				Config:      databaseConfig(project, name+"-renamed", `  version = "19"`),
				ExpectError: regexp.MustCompile(`(?s)Failed to upgrade database version.*live container`),
			},
		},
	})
}

// Protection turned on in the dashboard and never mentioned in the config used to
// be planned back to false by the next apply.
func TestAccDatabase_keepsDashboardDeletionProtection(t *testing.T) {
	project, name := testName("dbproj"), testName("db")
	const res = "hoststack_database.test"
	attrs := map[string]string{}
	protected := func(v string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr(res, "deletion_protection", v)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             databaseGone(t),
		Steps: []resource.TestStep{
			{
				Config: databaseConfig(project, name, "  deletion_protection = false"),
				Check:  resource.ComposeAggregateTestCheckFunc(protected("false"), captureAttrs(res, attrs)),
			},
			{
				PreConfig: func() {
					patchOutsideTerraform(t, func(d *ProviderData) string {
						return d.teamPath("/api/databases/%s/%s", attrs["id"])
					}, map[string]any{"deletionProtection": true})
				},
				// An unrelated change: the protection stays.
				Config: databaseConfig(project, name+"-renamed", ""),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(res, "name", name+"-renamed"), protected("true")),
			},
			{Config: databaseConfig(project, name+"-renamed", ""), PlanOnly: true},
			{Config: databaseConfig(project, name+"-renamed", "  deletion_protection = true"), PlanOnly: true},
			// Only an explicit false turns it off, which the final destroy needs.
			{Config: databaseConfig(project, name+"-renamed", "  deletion_protection = false"), Check: protected("false")},
		},
	})
}

// A new database takes the API's default: on in Production, which the default
// environment is. An explicit false is sent, so it can be created without.
func TestAccDatabase_protectedByDefaultInProduction(t *testing.T) {
	project, name := testName("dbproj"), testName("db")
	const res = "hoststack_database.test"
	protected := func(v string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr(res, "deletion_protection", v)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             databaseGone(t),
		Steps: []resource.TestStep{
			{Config: databaseConfig(project, name, ""), Check: protected("true")},
			{Config: databaseConfig(project, name, ""), PlanOnly: true},
			{Config: databaseConfig(project, name, ""), Destroy: true, ExpectError: regexp.MustCompile(`Deletion\s+protection\s+is\s+on`)},
			{Config: databaseConfig(project, name, "  deletion_protection = false"), Check: protected("false")},
		},
	})
}

func TestAccDatabase_mysqlVersionChangeRefused(t *testing.T) {
	project, name := testName("dbproj"), testName("mysql")
	cfg := func(version string) string {
		return hcl(projectConfig(project, "mysql"), fmt.Sprintf(`
resource "hoststack_database" "test" {
  project_id = hoststack_project.test.id
  name       = %q
  engine     = "mysql"
  version    = %q
  plan       = "micro"
  deletion_protection = false
}
`, name, version))
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             databaseGone(t),
		Steps: []resource.TestStep{
			{
				Config: cfg("8.4"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hoststack_database.test", "version", "8.4"),
					resource.TestCheckResourceAttr("hoststack_database.test", "disk_size_gb", "1"),
				),
			},
			{
				Config:      cfg("9.7"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`cannot upgrade mysql databases in place`),
			},
		},
	})
}
