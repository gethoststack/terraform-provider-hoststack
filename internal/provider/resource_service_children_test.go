package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// imageServiceConfig is a project with one image-backed web service,
// `hoststack_service.web`, which the child-resource tests hang off.
func imageServiceConfig(name string) string {
	return fmt.Sprintf(`
resource "hoststack_project" "test" {
  name = %q
}

resource "hoststack_service" "web" {
  project_id   = hoststack_project.test.id
  name         = "web"
  type         = "web_service"
  docker_image = "nginx:1.27"
  port         = 80
}
`, name)
}

func TestAccEnvVar(t *testing.T) {
	name := testName("env")
	cfg := func(plainValue, secretValue, target string, secret bool) string {
		return hcl(imageServiceConfig(name), fmt.Sprintf(`
resource "hoststack_env_var" "plain" {
  service_id = hoststack_service.web.id
  key        = "LOG_LEVEL"
  value      = %q
}

resource "hoststack_env_var" "secret" {
  service_id = hoststack_service.web.id
  key        = "API_TOKEN"
  value      = %q
  is_secret  = %t
  target     = %q
}
`, plainValue, secretValue, secret, target))
	}
	var plainID, secretID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_service", func(d *ProviderData, a map[string]string) string {
			return d.servicePath(a["id"], "")
		}),
		Steps: []resource.TestStep{
			{
				Config: cfg("info", "s3cret", "runtime", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr("hoststack_env_var.plain", "id", &plainID),
					sameAttr("hoststack_env_var.secret", "id", &secretID),
					resource.TestCheckResourceAttr("hoststack_env_var.plain", "value", "info"),
					resource.TestCheckResourceAttr("hoststack_env_var.plain", "target", "both"),
					resource.TestCheckResourceAttr("hoststack_env_var.plain", "is_secret", "false"),
					// The API masks secrets; state keeps the configured value.
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "value", "s3cret"),
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "is_secret", "true"),
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "target", "runtime"),
				),
			},
			{
				ResourceName:      "hoststack_env_var.plain",
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs("hoststack_env_var.plain", "service_id", "key"),
				ImportStateVerify: true,
			},
			{
				// A secret's value is revealed once on import.
				ResourceName:      "hoststack_env_var.secret",
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs("hoststack_env_var.secret", "service_id", "key"),
				ImportStateVerify: true,
			},
			{
				Config: cfg("debug", "rotated", "both", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr("hoststack_env_var.plain", "id", &plainID),
					sameAttr("hoststack_env_var.secret", "id", &secretID),
					resource.TestCheckResourceAttr("hoststack_env_var.plain", "value", "debug"),
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "value", "rotated"),
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "is_secret", "false"),
					resource.TestCheckResourceAttr("hoststack_env_var.secret", "target", "both"),
				),
			},
		},
	})
}

// createTestProjectWithDatabases makes a project and n small Redis databases in its default
// environment through the API (the database resource lives elsewhere) and
// deletes it when the test ends.
func createTestProjectWithDatabases(t *testing.T, name string, n int) (projectID string, dbIDs []string) {
	t.Helper()
	d := testAccData(t)
	ctx := context.Background()
	var p struct {
		Project struct {
			ID int64 `json:"id"`
		} `json:"project"`
	}
	if err := d.do(ctx, "POST", d.teamPath("/api/projects/%s"), map[string]any{"name": name}, &p); err != nil {
		t.Fatalf("creating project: %v", err)
	}
	projectID = idStr(p.Project.ID)
	t.Cleanup(func() {
		for _, id := range dbIDs {
			_ = d.do(ctx, "DELETE", d.teamPath("/api/databases/%s/%s", id), nil, nil)
		}
		if err := d.do(ctx, "DELETE", d.teamPath("/api/projects/%s/%s", projectID), nil, nil); err != nil {
			t.Logf("cleanup: deleting project %s: %v", projectID, err)
		}
	})
	for i := range n {
		var db struct {
			Database struct {
				ID int64 `json:"id"`
			} `json:"database"`
		}
		body := map[string]any{"name": fmt.Sprintf("%s-db%d", name, i), "engine": "redis", "projectId": p.Project.ID}
		if err := d.do(ctx, "POST", d.teamPath("/api/databases/%s"), body, &db); err != nil {
			t.Fatalf("creating database: %v", err)
		}
		dbIDs = append(dbIDs, idStr(db.Database.ID))
	}
	return projectID, dbIDs
}

func TestAccServiceLink(t *testing.T) {
	testAccPreCheck(t)
	name := testName("link")
	projectID, dbs := createTestProjectWithDatabases(t, name, 2)
	cfg := func(dbID, alias string) string {
		return fmt.Sprintf(`
resource "hoststack_service" "web" {
  project_id   = %q
  name         = "web"
  type         = "web_service"
  docker_image = "nginx:1.27"
  port         = 80
}

resource "hoststack_service_link" "cache" {
  service_id    = hoststack_service.web.id
  resource_type = "database"
  resource_id   = %q
  alias         = %q
}
`, projectID, dbID, alias)
	}
	var linkID string
	res := "hoststack_service_link.cache"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_service", func(d *ProviderData, a map[string]string) string {
			return d.servicePath(a["id"], "")
		}),
		Steps: []resource.TestStep{
			{
				Config: cfg(dbs[0], "REDIS"),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &linkID),
					resource.TestCheckResourceAttr(res, "alias", "REDIS"),
					resource.TestCheckResourceAttr(res, "resource_id", dbs[0]),
					resource.TestCheckResourceAttr(res, "resource_name", name+"-db0"),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs(res, "service_id", "id"),
				ImportStateVerify: true,
			},
			{
				// Alias changes in place.
				Config: cfg(dbs[0], "CACHE"),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &linkID),
					resource.TestCheckResourceAttr(res, "alias", "CACHE"),
				),
			},
			{
				// Another resource replaces the link.
				Config: cfg(dbs[1], "CACHE"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "resource_id", dbs[1]),
					resource.TestCheckResourceAttrWith(res, "id", func(v string) error {
						if v == linkID {
							return fmt.Errorf("link %s was updated in place; expected a new link", v)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccVolume(t *testing.T) {
	name := testName("vol")
	cfg := func(volName, mount string, size int, backup string) string {
		return hcl(imageServiceConfig(name), fmt.Sprintf(`
resource "hoststack_volume" "data" {
  service_id = hoststack_service.web.id
  name       = %q
  mount_path = %q
  size_gb    = %d
  %s
}
`, volName, mount, size, backup))
	}
	var volID string
	res := "hoststack_volume.data"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_service", func(d *ProviderData, a map[string]string) string {
			return d.servicePath(a["id"], "")
		}),
		Steps: []resource.TestStep{
			{
				Config: cfg("data", "/var/lib/app", 10, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &volID),
					resource.TestMatchResourceAttr(res, "public_id", regexp.MustCompile(`^vol_`)),
					resource.TestCheckResourceAttr(res, "size_gb", "10"),
					resource.TestCheckResourceAttrSet(res, "backup_enabled"),
					resource.TestCheckResourceAttrSet(res, "status"),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateIdFunc: importIDFromAttrs(res, "service_id", "id"),
				ImportStateVerify: true,
			},
			{
				// Grow, move and turn backups on in place.
				Config: cfg("data", "/app/data", 20, "backup_enabled = true"),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &volID),
					resource.TestCheckResourceAttr(res, "mount_path", "/app/data"),
					resource.TestCheckResourceAttr(res, "size_gb", "20"),
					resource.TestCheckResourceAttr(res, "backup_enabled", "true"),
				),
			},
			{
				Config: cfg("data", "/app/data", 20, "backup_enabled = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &volID),
					resource.TestCheckResourceAttr(res, "backup_enabled", "false"),
				),
			},
			{
				// Shrinking is impossible in place: the volume is replaced.
				// The new one gets another name and path: the API removes a
				// volume through the agent on its host and refuses its name and
				// path until then ("is being removed", which the provider waits
				// out — TestCreateVolumeWhenPathFree). There is no agent here.
				Config: cfg("data2", "/srv/data", 10, "backup_enabled = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "size_gb", "10"),
					resource.TestCheckResourceAttrWith(res, "id", func(v string) error {
						if v == volID {
							return fmt.Errorf("volume %s shrank in place; expected a replacement", v)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccUptimeCheck(t *testing.T) {
	name := testName("upc")
	res := "hoststack_uptime_check.web"
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: checkGone(t, "hoststack_service", func(d *ProviderData, a map[string]string) string {
			return d.servicePath(a["id"], "")
		}),
		Steps: []resource.TestStep{
			{
				Config: hcl(imageServiceConfig(name), `
resource "hoststack_uptime_check" "web" {
  service_id = hoststack_service.web.id
  path       = "/health"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(res, "id", "hoststack_service.web", "id"),
					resource.TestMatchResourceAttr(res, "public_id", regexp.MustCompile(`^upc_`)),
					resource.TestCheckResourceAttr(res, "path", "/health"),
					resource.TestCheckResourceAttr(res, "method", "GET"),
					resource.TestCheckResourceAttr(res, "interval_seconds", "60"),
					resource.TestCheckResourceAttr(res, "enabled", "true"),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// The API resets fields a PUT leaves out; the provider always
				// sends all of them, so path survives an interval change.
				Config: hcl(imageServiceConfig(name), `
resource "hoststack_uptime_check" "web" {
  service_id        = hoststack_service.web.id
  path              = "/health"
  method            = "HEAD"
  interval_seconds  = 120
  failure_threshold = 5
  enabled           = false
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "path", "/health"),
					resource.TestCheckResourceAttr(res, "method", "HEAD"),
					resource.TestCheckResourceAttr(res, "interval_seconds", "120"),
					resource.TestCheckResourceAttr(res, "failure_threshold", "5"),
					resource.TestCheckResourceAttr(res, "enabled", "false"),
				),
			},
			{
				// Removing the check deletes it; the service stays.
				Config: imageServiceConfig(name),
				Check: func(s *terraform.State) error {
					d := testAccData(t)
					id := s.RootModule().Resources["hoststack_service.web"].Primary.ID
					var out struct {
						Check *apiUptimeCheck `json:"check"`
					}
					if err := d.do(context.Background(), "GET", d.servicePath(id, "/uptime-check"), nil, &out); err != nil {
						return err
					}
					if out.Check != nil {
						return fmt.Errorf("uptime check still exists after removal")
					}
					return nil
				},
			},
		},
	})
}

func TestAccServiceDataSource(t *testing.T) {
	name := testName("dsvc")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: hcl(imageServiceConfig(name), `
data "hoststack_service" "by_id" {
  id = hoststack_service.web.id
}

data "hoststack_service" "by_name" {
  name       = hoststack_service.web.name
  project_id = hoststack_service.web.project_id
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.hoststack_service.by_id", "public_id", "hoststack_service.web", "public_id"),
					resource.TestCheckResourceAttr("data.hoststack_service.by_id", "docker_image", "nginx:1.27"),
					resource.TestCheckResourceAttr("data.hoststack_service.by_id", "port", "80"),
					resource.TestCheckResourceAttr("data.hoststack_service.by_id", "type", "web_service"),
					resource.TestCheckResourceAttrPair("data.hoststack_service.by_name", "id", "hoststack_service.web", "id"),
					resource.TestCheckResourceAttrPair("data.hoststack_service.by_name", "environment_id", "hoststack_service.web", "environment_id"),
					resource.TestCheckResourceAttrPair("data.hoststack_service.by_name", "internal_url", "hoststack_service.web", "internal_url"),
				),
			},
			{
				Config: hcl(imageServiceConfig(name), `
data "hoststack_service" "missing" {
  name       = "no-such-service"
  project_id = hoststack_project.test.id
}
`),
				ExpectError: regexp.MustCompile(`no service named "no-such-service"`),
			},
		},
	})
}
