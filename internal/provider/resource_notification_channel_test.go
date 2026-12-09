package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func channelConfig(name, typ, url, events string, active bool) string {
	return fmt.Sprintf(`
resource "hoststack_notification_channel" "test" {
  name        = %q
  type        = %q
  webhook_url = %q
  events      = %s
  active      = %t
}
`, name, typ, url, events, active)
}

// channelsGone checks the channel list, as there is no GET for one channel.
func channelsGone(t *testing.T) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		d := testAPI(t)
		var out struct {
			Channels []apiNotificationChannel `json:"channels"`
		}
		if err := d.do(context.Background(), "GET", d.teamPath("/api/notifications/%s/channels"), nil, &out); err != nil {
			return err
		}
		for _, rs := range s.RootModule().Resources {
			if rs.Type != "hoststack_notification_channel" {
				continue
			}
			for _, ch := range out.Channels {
				if strconv.FormatInt(ch.ID, 10) == rs.Primary.ID {
					return fmt.Errorf("notification channel %s still exists", rs.Primary.ID)
				}
			}
		}
		return nil
	}
}

func TestAccNotificationChannel(t *testing.T) {
	name := testName("chan")
	const res = "hoststack_notification_channel.test"
	// A placeholder in Slack's shape, built up so secret scanners don't read it as a real webhook.
	hook := "https://hooks.slack.com/services/" + "T00000000/B00000000/" + strings.Repeat("X", 24)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             channelsGone(t),
		Steps: []resource.TestStep{
			{
				Config:      channelConfig(name, "email", "not-an-address", `[]`, true),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid email address`),
			},
			{
				Config:      channelConfig(name, "slack", hook, `["deploy.exploded"]`, true),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`deploy\.exploded`),
			},
			{
				Config: channelConfig(name, "slack", hook, `["deploy.failed", "service.uptime_down"]`, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "name", name),
					resource.TestCheckResourceAttr(res, "type", "slack"),
					resource.TestCheckResourceAttr(res, "webhook_url", hook),
					resource.TestCheckResourceAttr(res, "active", "true"),
					resource.TestCheckResourceAttr(res, "events.#", "2"),
					resource.TestCheckTypeSetElemAttr(res, "events.*", "service.uptime_down"),
					resource.TestCheckNoResourceAttr(res, "auto_disabled_at"),
				),
			},
			{
				ResourceName:      res,
				ImportState:       true,
				ImportStateVerify: true,
				// Stored encrypted and never returned by the API.
				ImportStateVerifyIgnore: []string{"webhook_url"},
			},
			{
				Config: channelConfig(name+"-2", "slack", hook, `["deploy.failed"]`, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "name", name+"-2"),
					resource.TestCheckResourceAttr(res, "active", "false"),
					resource.TestCheckResourceAttr(res, "events.#", "1"),
				),
			},
		},
	})
}

func TestAccNotificationChannel_emailNoEvents(t *testing.T) {
	name := testName("mail")
	const res = "hoststack_notification_channel.test"
	mailConfig := fmt.Sprintf(`
resource "hoststack_notification_channel" "test" {
  name        = %q
  type        = "email"
  webhook_url = "alerts@example.com"
  active      = false
}
`, name)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             channelsGone(t),
		Steps: []resource.TestStep{
			{
				Config: mailConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "events.#", "0"),
					resource.TestCheckResourceAttr(res, "active", "false"),
				),
			},
			{ResourceName: res, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"webhook_url"}},
			{
				// Changing the address replaces the channel.
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionReplace)},
				},
				Config: fmt.Sprintf(`
resource "hoststack_notification_channel" "test" {
  name        = %q
  type        = "email"
  webhook_url = "oncall@example.com"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "webhook_url", "oncall@example.com"),
					resource.TestCheckResourceAttr(res, "active", "true"),
				),
			},
		},
	})
}

// An imported channel has no URL in state (the API never returns it); the
// first apply records the configured URL in place rather than replacing it.
func TestAccNotificationChannel_importAdoptsURL(t *testing.T) {
	testAccPreCheck(t)
	name := testName("imp")
	const res = "hoststack_notification_channel.test"
	d := testAPI(t)
	var out struct {
		Channel apiNotificationChannel `json:"channel"`
	}
	body := map[string]any{"type": "email", "name": name, "webhookUrl": "ops@example.com", "events": []string{"deploy.failed"}}
	if err := d.do(context.Background(), "POST", d.teamPath("/api/notifications/%s/channels"), body, &out); err != nil {
		t.Fatalf("creating channel: %v", err)
	}
	id := strconv.FormatInt(out.Channel.ID, 10)
	t.Cleanup(func() {
		_ = d.do(context.Background(), "DELETE", d.teamPath("/api/notifications/%s/channels/%s", id), nil, nil)
	})
	// The import step writes its own working directory, which needs the
	// provider's source spelled out.
	cfg := `terraform {
  required_providers {
    hoststack = { source = "gethoststack/hoststack" }
  }
}
` + channelConfig(name, "email", "ops@example.com", `["deploy.failed"]`, true)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             channelsGone(t),
		Steps: []resource.TestStep{
			{Config: cfg, ResourceName: res, ImportState: true, ImportStateId: id, ImportStatePersist: true},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", id),
					resource.TestCheckResourceAttr(res, "webhook_url", "ops@example.com"),
				),
			},
		},
	})
}
