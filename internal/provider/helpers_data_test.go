package provider

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/gethoststack/terraform-provider-hoststack/internal/client"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testTeamID is the team acceptance tests act on (HOSTSTACK_TEAM_ID, else 1 —
// the seeded team of a local API).
func testTeamID() string {
	if t := os.Getenv("HOSTSTACK_TEAM_ID"); t != "" {
		return t
	}
	return "1"
}

// testAPI is a client on the acceptance-test API, for fixtures Terraform does
// not manage and for CheckDestroy.
func testAPI(t *testing.T) *ProviderData {
	t.Helper()
	testAccPreCheck(t)
	return &ProviderData{
		Client: client.New(os.Getenv("HOSTSTACK_API_URL"), os.Getenv("HOSTSTACK_API_KEY"), "terraform-provider-hoststack/acctest"),
		TeamID: testTeamID(),
	}
}

// testFixtureService creates a project and a service in it straight through
// the API (there is no hoststack_service resource on this branch) and removes
// both when the test ends. It returns the project and service ids.
func testFixtureService(t *testing.T) (projectID, serviceID string) {
	t.Helper()
	testAccPreCheck(t)
	d := testAPI(t)
	ctx := context.Background()
	var p struct {
		Project struct {
			ID int64 `json:"id"`
		} `json:"project"`
	}
	if err := d.do(ctx, "POST", d.teamPath("/api/projects/%s"), map[string]any{"name": testName("fixture")}, &p); err != nil {
		t.Fatalf("creating fixture project: %v", err)
	}
	projectID = strconv.FormatInt(p.Project.ID, 10)
	t.Cleanup(func() { _ = d.do(ctx, "DELETE", d.teamPath("/api/projects/%s/%s", projectID), nil, nil) })

	var s struct {
		Service struct {
			ID int64 `json:"id"`
		} `json:"service"`
	}
	body := map[string]any{"name": testName("svc"), "type": "web_service", "projectId": p.Project.ID, "dockerImage": "nginx:alpine"}
	if err := d.do(ctx, "POST", d.teamPath("/api/services/%s"), body, &s); err != nil {
		t.Fatalf("creating fixture service: %v", err)
	}
	serviceID = strconv.FormatInt(s.Service.ID, 10)
	t.Cleanup(func() { _ = d.do(ctx, "DELETE", d.teamPath("/api/services/%s/%s", serviceID), nil, nil) })
	return projectID, serviceID
}

// captureAttrs copies a resource's state attributes out of a check, for a later PreConfig.
func captureAttrs(name string, into map[string]string) func(*terraform.State) error {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not in state", name)
		}
		for k, v := range rs.Primary.Attributes {
			into[k] = v
		}
		return nil
	}
}

// patchOutsideTerraform changes an object the way the dashboard does.
func patchOutsideTerraform(t *testing.T, apiPath func(d *ProviderData) string, body map[string]any) {
	t.Helper()
	d := testAPI(t)
	if err := d.do(context.Background(), "PATCH", apiPath(d), body, nil); err != nil {
		t.Fatalf("patching outside Terraform: %v", err)
	}
}

// checkGone is a CheckDestroy that asserts every resource of this type now
// answers 404 at the path built from its state.
func checkGone(t *testing.T, resourceType string, apiPath func(d *ProviderData, attrs map[string]string) string) func(*terraform.State) error {
	return func(s *terraform.State) error {
		d := testAPI(t)
		for _, rs := range s.RootModule().Resources {
			if rs.Type != resourceType {
				continue
			}
			err := d.do(context.Background(), "GET", apiPath(d, rs.Primary.Attributes), nil, nil)
			if err == nil {
				return fmt.Errorf("%s %s still exists", resourceType, rs.Primary.ID)
			}
			if !client.IsNotFound(err) {
				return fmt.Errorf("checking %s %s: %w", resourceType, rs.Primary.ID, err)
			}
		}
		return nil
	}
}
