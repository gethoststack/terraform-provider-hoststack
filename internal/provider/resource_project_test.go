package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func projectConfig(name, description string) string {
	return fmt.Sprintf(`
resource "hoststack_project" "test" {
  name        = %q
  description = %q
}
`, name, description)
}

func TestAccProject(t *testing.T) {
	name := testName("project")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: projectConfig(name, "first"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hoststack_project.test", "name", name),
					resource.TestCheckResourceAttr("hoststack_project.test", "description", "first"),
					resource.TestCheckResourceAttr("hoststack_project.test", "region", "eu-central-1"),
					resource.TestMatchResourceAttr("hoststack_project.test", "public_id", regexp.MustCompile(`^prj_`)),
					resource.TestMatchResourceAttr("hoststack_project.test", "production_environment_id", regexp.MustCompile(`^[0-9]+$`)),
				),
			},
			{
				ResourceName:      "hoststack_project.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: projectConfig(name+"-renamed", "second"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hoststack_project.test", "name", name+"-renamed"),
					resource.TestCheckResourceAttr("hoststack_project.test", "description", "second"),
				),
			},
		},
	})
}

func TestAccEnvironment(t *testing.T) {
	name := testName("env")
	cfg := func(envName string, protected bool) string {
		return hcl(projectConfig(name, "env test"), fmt.Sprintf(`
resource "hoststack_environment" "staging" {
  project_id   = hoststack_project.test.id
  name         = %q
  type         = "staging"
  is_protected = %t
}
`, envName, protected))
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg("staging", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("hoststack_environment.staging", "type", "staging"),
					resource.TestCheckResourceAttr("hoststack_environment.staging", "is_protected", "true"),
					resource.TestCheckResourceAttr("hoststack_environment.staging", "is_default", "false"),
					resource.TestCheckResourceAttrPair("hoststack_environment.staging", "project_id", "hoststack_project.test", "id"),
				),
			},
			{
				ResourceName:      "hoststack_environment.staging",
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs("hoststack_environment.staging", "project_id", "id"),
				ImportStateVerify: true,
			},
			// Protection off before destroy, or the API refuses to delete it.
			{Config: cfg("stage", false), Check: resource.TestCheckResourceAttr("hoststack_environment.staging", "name", "stage")},
		},
	})
}

func TestAccEnvironment_keepsDashboardProtection(t *testing.T) {
	project := testName("env")
	const res = "hoststack_environment.staging"
	attrs := map[string]string{}
	cfg := func(name, extra string) string {
		return hcl(projectConfig(project, "env test"), fmt.Sprintf(`
resource "hoststack_environment" "staging" {
  project_id = hoststack_project.test.id
  name       = %q
  type       = "staging"
%s
}
`, name, extra))
	}
	protected := func(v string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr(res, "is_protected", v)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("staging", ""), Check: resource.ComposeAggregateTestCheckFunc(protected("false"), captureAttrs(res, attrs))},
			{
				PreConfig: func() {
					patchOutsideTerraform(t, func(d *ProviderData) string {
						return d.teamPath("/api/environments/%s/%s/%s", attrs["project_id"], attrs["id"])
					}, map[string]any{"isProtected": true})
				},
				Config: cfg("stage", ""),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(res, "name", "stage"), protected("true")),
			},
			{Config: cfg("stage", ""), PlanOnly: true},
			{Config: cfg("stage", "  is_protected = false"), Check: protected("false")},
		},
	})
}
