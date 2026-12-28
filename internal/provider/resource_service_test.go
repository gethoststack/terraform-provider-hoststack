package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccData is a provider client for checks that talk to the API directly.
func testAccData(t *testing.T) *ProviderData {
	t.Helper()
	testAccPreCheck(t)
	c := client.New(os.Getenv("HOSTSTACK_API_URL"), os.Getenv("HOSTSTACK_API_KEY"), "terraform-provider-hoststack/test")
	team, err := resolveTeam(context.Background(), c, os.Getenv("HOSTSTACK_TEAM_ID"))
	if err != nil {
		t.Fatalf("resolving team: %v", err)
	}
	return &ProviderData{Client: c, TeamID: team}
}

// checkGone returns a CheckDestroy that asserts every resource of the given
// type answers 404 at the path built from its state.
func checkServiceGone(t *testing.T) resource.TestCheckFunc {
	return checkGone(t, "hoststack_service", func(d *ProviderData, a map[string]string) string {
		return d.servicePath(a["id"], "")
	})
}

// sameAttr records an attribute in the first step and asserts it unchanged
// later (an in-place update must keep the service's id).
func sameAttr(name, key string, saved *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		v := rs.Primary.Attributes[key]
		if *saved == "" {
			*saved = v
			return nil
		}
		if v != *saved {
			return fmt.Errorf("%s.%s changed from %s to %s (resource was replaced)", name, key, *saved, v)
		}
		return nil
	}
}

func serviceProjectConfig(name string) string {
	return fmt.Sprintf(`
resource "hoststack_project" "test" {
  name = %q
}

resource "hoststack_environment" "staging" {
  project_id = hoststack_project.test.id
  name       = "staging"
  type       = "staging"
}
`, name)
}

func TestAccService(t *testing.T) {
	name := testName("svc")
	base := serviceProjectConfig(name)
	var id string
	res := "hoststack_service.web"

	step1 := hcl(base, fmt.Sprintf(`
resource "hoststack_service" "web" {
  project_id          = hoststack_project.test.id
  name                = %q
  type                = "web_service"
  docker_image        = "nginx:1.27"
  port                = 80
  health_check_path   = "/"
  registry_username   = "puller"
  registry_password   = "hunter2"
  waf_mode            = "detect"
  waf_disabled_rules  = [942100, 920350]
  shield_exempt_paths = ["/api/webhooks/*"]
}
`, name))

	step3 := hcl(base, fmt.Sprintf(`
resource "hoststack_service" "web" {
  project_id                = hoststack_project.test.id
  name                      = "%s-renamed"
  type                      = "web_service"
  docker_image              = "nginx:1.28"
  port                      = 8080
  health_check_path         = "/healthz"
  registry_username         = "puller"
  registry_password         = "hunter3"
  waf_mode                  = "block"
  waf_disabled_rules        = [942100]
  shield_exempt_paths       = []
  cpu_burst                 = "strict"
  plan                      = "small"
  edge_rate_limit_rps       = 200
  edge_proxy                = "bunny"
  edge_proxy_origin_lock    = true
  edge_proxy_lock_platform_url = true
  pre_deploy_command        = "echo migrate"
  health_check_interval     = 60
  deploy_strategy           = "recreate"
  ai_crawlers               = "block_training"
  build_timeout_seconds     = 900
  auto_deploy               = false
  pull_request_previews     = false
}
`, name))

	// Same settings, moved to the staging environment.
	step4 := strings.Replace(step3, `project_id                = hoststack_project.test.id`,
		"project_id = hoststack_project.test.id\n  environment_id = hoststack_environment.staging.id", 1)

	// Nullable settings removed from the configuration are cleared.
	step5 := hcl(base, fmt.Sprintf(`
resource "hoststack_service" "web" {
  project_id     = hoststack_project.test.id
  environment_id = hoststack_environment.staging.id
  name           = "%s-renamed"
  type           = "web_service"
  docker_image   = "nginx:1.28"
  auto_deploy    = false
}
`, name))

	// And back to Production. Besides testing the move back, this lets the
	// staging environment be destroyed: the API refuses to delete an
	// environment that still holds a soft-deleted service row
	// (apps/api/src/services/environment.service.ts, the svcCounts check).
	step6 := strings.Replace(step5, "hoststack_environment.staging.id", "hoststack_project.test.production_environment_id", 1)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkServiceGone(t),
		Steps: []resource.TestStep{
			{
				Config: step1,
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &id),
					resource.TestMatchResourceAttr(res, "public_id", regexp.MustCompile(`^svc_`)),
					resource.TestCheckResourceAttrPair(res, "environment_id", "hoststack_project.test", "production_environment_id"),
					resource.TestCheckResourceAttr(res, "docker_image", "nginx:1.27"),
					resource.TestCheckResourceAttr(res, "port", "80"),
					resource.TestCheckResourceAttr(res, "plan", "micro"),
					resource.TestCheckResourceAttr(res, "branch", "main"),
					resource.TestCheckResourceAttr(res, "root_directory", "/"),
					resource.TestCheckResourceAttr(res, "auto_deploy", "true"),
					resource.TestCheckResourceAttr(res, "pull_request_previews", "true"),
					resource.TestCheckResourceAttr(res, "health_check_path", "/"),
					resource.TestCheckResourceAttr(res, "cpu_burst", "inherit"),
					resource.TestCheckResourceAttr(res, "waf_mode", "detect"),
					resource.TestCheckResourceAttr(res, "waf_disabled_rules.#", "2"),
					resource.TestCheckTypeSetElemAttr(res, "waf_disabled_rules.*", "920350"),
					resource.TestCheckResourceAttr(res, "shield_exempt_paths.#", "1"),
					resource.TestCheckResourceAttr(res, "shield_mode", "auto"),
					resource.TestCheckResourceAttr(res, "deploy_strategy", "rolling"),
					resource.TestCheckResourceAttr(res, "edge_proxy_lock_platform_url", "false"),
					resource.TestCheckResourceAttr(res, "registry_username", "puller"),
					resource.TestCheckNoResourceAttr(res, "edge_rate_limit_rps"),
					resource.TestCheckResourceAttr(res, "slug", name),
					resource.TestCheckResourceAttrSet(res, "internal_url"),
				),
			},
			{
				ResourceName:            res,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"registry_password"},
			},
			{
				Config: step3,
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &id),
					resource.TestCheckResourceAttr(res, "name", name+"-renamed"),
					resource.TestCheckResourceAttr(res, "slug", name+"-renamed"),
					resource.TestCheckResourceAttr(res, "docker_image", "nginx:1.28"),
					resource.TestCheckResourceAttr(res, "port", "8080"),
					resource.TestCheckResourceAttr(res, "plan", "small"),
					resource.TestCheckResourceAttr(res, "cpu_burst", "strict"),
					resource.TestCheckResourceAttr(res, "waf_mode", "block"),
					resource.TestCheckResourceAttr(res, "waf_disabled_rules.#", "1"),
					resource.TestCheckResourceAttr(res, "shield_exempt_paths.#", "0"),
					resource.TestCheckResourceAttr(res, "edge_rate_limit_rps", "200"),
					resource.TestCheckResourceAttr(res, "edge_proxy", "bunny"),
					resource.TestCheckResourceAttr(res, "edge_proxy_origin_lock", "true"),
					resource.TestCheckResourceAttr(res, "edge_proxy_lock_platform_url", "true"),
					resource.TestCheckResourceAttr(res, "pre_deploy_command", "echo migrate"),
					resource.TestCheckResourceAttr(res, "health_check_interval", "60"),
					resource.TestCheckResourceAttr(res, "deploy_strategy", "recreate"),
					resource.TestCheckResourceAttr(res, "ai_crawlers", "block_training"),
					resource.TestCheckResourceAttr(res, "build_timeout_seconds", "900"),
					resource.TestCheckResourceAttr(res, "auto_deploy", "false"),
					resource.TestCheckResourceAttr(res, "pull_request_previews", "false"),
				),
			},
			{
				Config: step4,
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &id),
					resource.TestCheckResourceAttrPair(res, "environment_id", "hoststack_environment.staging", "id"),
				),
			},
			{
				Config: step5,
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &id),
					resource.TestCheckNoResourceAttr(res, "edge_rate_limit_rps"),
					resource.TestCheckNoResourceAttr(res, "pre_deploy_command"),
					resource.TestCheckNoResourceAttr(res, "build_timeout_seconds"),
					resource.TestCheckNoResourceAttr(res, "health_check_path"),
					resource.TestCheckNoResourceAttr(res, "registry_username"),
					resource.TestCheckNoResourceAttr(res, "registry_password"),
					// Optional+Computed settings left out keep their value.
					resource.TestCheckResourceAttr(res, "waf_mode", "block"),
					resource.TestCheckResourceAttr(res, "cpu_burst", "strict"),
					resource.TestCheckResourceAttr(res, "edge_proxy_lock_platform_url", "true"),
				),
			},
			{
				Config: step6,
				Check: resource.ComposeAggregateTestCheckFunc(
					sameAttr(res, "id", &id),
					resource.TestCheckResourceAttrPair(res, "environment_id", "hoststack_project.test", "production_environment_id"),
				),
			},
		},
	})
}

// Repository-backed services need a connected GitHub App or a reachable Git
// host, which a local API does not have, so their request bodies are checked
// here instead.
func TestServiceRequestBodies(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	state := emptyServiceModel()
	state.Name = types.StringValue("api")
	state.GithubRepo = types.StringValue("acme/api")
	state.InstallCommand = types.StringValue("npm ci")
	state.PreDeployCommand = types.StringValue("migrate")
	state.EdgeRateLimitRPS = types.Int64Value(200)
	state.WafDisabledRules = int64Set([]int64{1})

	plan := *state
	plan.GithubRepo = types.StringValue("ACME/API") // same repo, other case: not sent
	plan.InstallCommand = types.StringNull()        // cleared
	plan.PreDeployCommand = types.StringNull()
	plan.EdgeRateLimitRPS = types.Int64Null()
	plan.WafDisabledRules = int64Set(nil)
	plan.Branch = types.StringUnknown() // computed, not configured: not sent

	b := serviceUpdateBody(&plan, state)
	if _, ok := b["githubRepo"]; ok {
		t.Errorf("githubRepo sent for a case-only change: %v", b)
	}
	if v, ok := b["installCommand"]; !ok || v != nil {
		t.Errorf("installCommand should be sent as null, got %v", b)
	}
	if _, ok := b["branch"]; ok {
		t.Errorf("unknown branch must not be sent: %v", b)
	}
	cb := serviceConfigBody(ctx, &plan, state, &diags)
	if cb["preDeployCommand"] != "" {
		t.Errorf("preDeployCommand should be cleared with \"\", got %#v", cb["preDeployCommand"])
	}
	if v, ok := cb["edgeRateLimitRps"]; !ok || v != nil {
		t.Errorf("edgeRateLimitRps should be sent as null, got %v", cb)
	}
	if rules, ok := cb["wafDisabledRules"].([]int64); !ok || len(rules) != 0 {
		t.Errorf("wafDisabledRules should be sent as [], got %#v", cb["wafDisabledRules"])
	}

	// A git URL service with a token; a new URL resends the token so a
	// host change does not drop it.
	gitState := emptyServiceModel()
	gitState.GitRepoURL = types.StringValue("https://codeberg.org/a/b.git")
	gitState.GitAuth = types.ObjectValueMust(gitAuthAttrTypes, map[string]attr.Value{
		"username": types.StringNull(), "token": types.StringValue("tok"),
	})
	gitPlan := *gitState
	gitPlan.GitRepoURL = types.StringValue("https://git.example.com/a/b.git")
	b = serviceUpdateBody(&gitPlan, gitState)
	if b["gitRepoUrl"] != "https://git.example.com/a/b.git" {
		t.Errorf("gitRepoUrl not sent: %v", b)
	}
	auth, ok := b["gitAuth"].(map[string]any)
	if !ok || auth["token"] != "tok" {
		t.Errorf("gitAuth token should be resent with a new URL, got %#v", b["gitAuth"])
	}
	// Removing git_auth sends null.
	gitPlan = *gitState
	gitPlan.GitAuth = types.ObjectNull(gitAuthAttrTypes)
	b = serviceUpdateBody(&gitPlan, gitState)
	if v, ok := b["gitAuth"]; !ok || v != nil {
		t.Errorf("gitAuth should be sent as null when removed, got %v", b)
	}
	if diags.HasError() {
		t.Fatal(diags)
	}
}
