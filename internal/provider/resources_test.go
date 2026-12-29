package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

func TestAccCheck(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "downbeat_check" "c" {
  name             = %[1]q
  interval_seconds = 3600
}

data "downbeat_check" "new" {
  id = downbeat_check.c.id
}`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("downbeat_check.c", "id"),
					resource.TestCheckResourceAttr("downbeat_check.c", "status", "new"),
					resource.TestCheckResourceAttr("downbeat_check.c", "time_zone", "UTC"),
					resource.TestCheckResourceAttr("downbeat_check.c", "grace_seconds", "300"),
					resource.TestCheckResourceAttr("downbeat_check.c", "max_runtime_seconds", "0"),
					resource.TestCheckResourceAttr("downbeat_check.c", "paused", "false"),
					resource.TestCheckResourceAttr("downbeat_check.c", "alert_emails.#", "0"),
					resource.TestMatchResourceAttr("downbeat_check.c", "ping_url", regexp.MustCompile(`/ping/\S+$`)),
					// Watched from the start, before any run.
					resource.TestCheckResourceAttrSet("data.downbeat_check.new", "next_deadline"),
					resource.TestCheckNoResourceAttr("data.downbeat_check.new", "last_ping_at"),
					resource.TestCheckNoResourceAttr("data.downbeat_check.new", "run_started_at"),
				),
			},
			{
				// Interval to cron, with everything else set too.
				Config: fmt.Sprintf(`
resource "downbeat_channel" "w" {
  kind = "webhook"
  url  = "https://example.com/tf-acc/%[1]s"
  name = %[1]q
}

resource "downbeat_check" "c" {
  name                = "%[1]s renamed"
  cron                = "0 3 * * *"
  time_zone           = "Asia/Tbilisi"
  grace_seconds       = 900
  max_runtime_seconds = 1800
  alert_emails        = ["ops@example.com", "dev@example.com"]
  channel_ids         = [downbeat_channel.w.id]
  paused              = true
  heartbeat_seconds   = 300
  assertions = [
    { metric = "rows", op = ">", value = 0 },
    { metric = "duration", op = "<=", value = 5400.5 },
  ]
}`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_check.c", "name", name+" renamed"),
					resource.TestCheckResourceAttr("downbeat_check.c", "cron", "0 3 * * *"),
					resource.TestCheckNoResourceAttr("downbeat_check.c", "interval_seconds"),
					resource.TestCheckResourceAttr("downbeat_check.c", "time_zone", "Asia/Tbilisi"),
					resource.TestCheckResourceAttr("downbeat_check.c", "grace_seconds", "900"),
					resource.TestCheckResourceAttr("downbeat_check.c", "max_runtime_seconds", "1800"),
					resource.TestCheckResourceAttr("downbeat_check.c", "alert_emails.#", "2"),
					resource.TestCheckTypeSetElemAttr("downbeat_check.c", "alert_emails.*", "ops@example.com"),
					resource.TestCheckResourceAttr("downbeat_check.c", "channel_ids.#", "1"),
					resource.TestCheckTypeSetElemAttrPair("downbeat_check.c", "channel_ids.*", "downbeat_channel.w", "id"),
					resource.TestCheckResourceAttr("downbeat_check.c", "paused", "true"),
					resource.TestCheckResourceAttr("downbeat_check.c", "status", "paused"),
					resource.TestCheckResourceAttr("downbeat_check.c", "heartbeat_seconds", "300"),
					resource.TestCheckResourceAttr("downbeat_check.c", "assertions.#", "2"),
					resource.TestCheckResourceAttr("downbeat_check.c", "assertions.0.metric", "rows"),
					resource.TestCheckResourceAttr("downbeat_check.c", "assertions.0.op", ">"),
					resource.TestCheckResourceAttr("downbeat_check.c", "assertions.1.value", "5400.5"),
				),
			},
			{
				ResourceName:      "downbeat_check.c",
				ImportState:       true,
				ImportStateVerify: true,
				// status can move on between the apply and the import.
				ImportStateVerifyIgnore: []string{"status"},
			},
			{
				// Back to an interval, resumed, alerts removed.
				Config: fmt.Sprintf(`
resource "downbeat_check" "c" {
  name             = %[1]q
  interval_seconds = 600
}

data "downbeat_check" "by_name" {
  name = downbeat_check.c.name
}

data "downbeat_check" "by_id" {
  id = downbeat_check.c.id
}`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_check.c", "interval_seconds", "600"),
					resource.TestCheckNoResourceAttr("downbeat_check.c", "cron"),
					resource.TestCheckResourceAttr("downbeat_check.c", "paused", "false"),
					// It never reported a run, so resuming leaves it new.
					resource.TestCheckResourceAttr("downbeat_check.c", "status", "new"),
					resource.TestCheckResourceAttrSet("data.downbeat_check.by_id", "next_deadline"),
					resource.TestCheckResourceAttr("downbeat_check.c", "alert_emails.#", "0"),
					resource.TestCheckResourceAttr("downbeat_check.c", "channel_ids.#", "0"),
					resource.TestCheckResourceAttr("downbeat_check.c", "heartbeat_seconds", "0"),
					resource.TestCheckResourceAttr("downbeat_check.c", "assertions.#", "0"),
					resource.TestCheckResourceAttrPair("data.downbeat_check.by_name", "id", "downbeat_check.c", "id"),
					resource.TestCheckResourceAttrPair("data.downbeat_check.by_id", "ping_url", "downbeat_check.c", "ping_url"),
					resource.TestCheckResourceAttr("data.downbeat_check.by_id", "interval_seconds", "600"),
					resource.TestCheckNoResourceAttr("data.downbeat_check.by_id", "kubernetes"),
				),
			},
		},
	})
}

func TestAccCheckInvalid(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "downbeat_check" "c" {
  name             = "tf-acc both"
  cron             = "@daily"
  interval_seconds = 60
}`,
				ExpectError: regexp.MustCompile(`(?s)cron.*interval_seconds`),
			},
			{
				Config: `
resource "downbeat_check" "c" {
  name = "tf-acc bad cron"
  cron = "not a cron"
}`,
				ExpectError: regexp.MustCompile(`422`),
			},
			{
				Config: `
resource "downbeat_check" "c" {
  name              = "tf-acc bad heartbeat"
  interval_seconds  = 60
  heartbeat_seconds = 10
}`,
				ExpectError: regexp.MustCompile(`heartbeat_seconds`),
			},
			{
				Config: `
resource "downbeat_check" "c" {
  name             = "tf-acc bad assertion"
  interval_seconds = 60
  assertions       = [{ metric = "Rows", op = "=>", value = 1 }]
}`,
				ExpectError: regexp.MustCompile(`(?s)(lower-case.*must be one of|must be one of.*lower-case)`),
			},
		},
	})
}

func TestAccChannel(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	cfg := func(n, url string) string {
		return fmt.Sprintf(`
resource "downbeat_channel" "w" {
  kind = "webhook"
  url  = %q
  name = %q
}

data "downbeat_channel" "by_name" {
  name = downbeat_channel.w.name
  kind = "webhook"
}`, url, n)
	}
	var firstID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(name, "https://example.com/tf-acc/"+name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_channel.w", "signing_secret", regexp.MustCompile(`^whsec_`)),
					resource.TestCheckResourceAttr("downbeat_channel.w", "target", "example.com/…"),
					resource.TestCheckResourceAttrPair("data.downbeat_channel.by_name", "id", "downbeat_channel.w", "id"),
					resource.TestCheckResourceAttr("data.downbeat_channel.by_name", "checks", "0"),
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources["downbeat_channel.w"].Primary.ID
						return nil
					},
				),
			},
			{
				// A rename changes it in place.
				Config: cfg(name+"-2", "https://example.com/tf-acc/"+name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_channel.w", "name", name+"-2"),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources["downbeat_channel.w"].Primary.ID; id != firstID {
							return fmt.Errorf("rename replaced the channel: %s -> %s", firstID, id)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "downbeat_channel.w",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"url", "signing_secret"},
			},
			{
				// A new address makes a new channel.
				Config: cfg(name+"-2", "https://example.com/tf-acc/"+name+"/v2"),
				Check: func(s *terraform.State) error {
					if id := s.RootModule().Resources["downbeat_channel.w"].Primary.ID; id == firstID {
						return fmt.Errorf("a new url kept channel %s", id)
					}
					return nil
				},
			},
			{
				// Default name.
				Config: fmt.Sprintf(`
resource "downbeat_channel" "s" {
  kind = "slack"
  url  = "https://hooks.slack.com/services/T000/B000/%s"
}`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_channel.s", "name", "Slack"),
					resource.TestCheckNoResourceAttr("downbeat_channel.s", "signing_secret"),
				),
			},
		},
	})
}

func TestAccChannelRunDetails(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	cfg := func(n, extra string) string {
		return fmt.Sprintf(`
resource "downbeat_channel" "w" {
  kind = "webhook"
  url  = "https://example.com/tf-acc/%s"
  name = %q
  %s
}`, name, n, extra)
	}
	const on, off = "include_run_details = true", "include_run_details = false"
	var id string
	// outside flips the switch as someone in the interface would.
	outside := func(v bool) func() {
		return func() {
			c := client.New(os.Getenv("DOWNBEAT_BASE_URL"), os.Getenv("DOWNBEAT_API_KEY"), "test")
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.UpdateChannel(context.Background(), n, client.ChannelPatch{IncludeRunDetails: &v}); err != nil {
				t.Fatal(err)
			}
		}
	}
	is := func(n, v string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr("downbeat_channel.w", "name", n),
			resource.TestCheckResourceAttr("downbeat_channel.w", "include_run_details", v),
			resource.TestCheckResourceAttrPtr("downbeat_channel.w", "id", &id), // never replaced
		)
	}
	planned := func(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("downbeat_channel.w", a)}}
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(name, "") + `
resource "downbeat_channel" "on" {
  kind                = "slack"
  url                 = "https://hooks.slack.com/services/T000/B000/x"
  include_run_details = true
}

data "downbeat_channel" "on" {
  id = downbeat_channel.on.id
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					func(s *terraform.State) error {
						id = s.RootModule().Resources["downbeat_channel.w"].Primary.ID
						return nil
					},
					resource.TestCheckResourceAttr("downbeat_channel.w", "include_run_details", "false"),
					resource.TestCheckResourceAttr("downbeat_channel.on", "include_run_details", "true"),
					resource.TestCheckResourceAttr("data.downbeat_channel.on", "include_run_details", "true"),
				),
			},
			{
				// Not in the configuration: what the interface set stays.
				PreConfig:        outside(true),
				Config:           cfg(name, ""),
				ConfigPlanChecks: planned(plancheck.ResourceActionNoop),
				Check:            is(name, "true"),
			},
			{
				ResourceName:            "downbeat_channel.w",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"url", "signing_secret"},
			},
			{
				// A rename leaves it on.
				Config: cfg(name+"-2", ""),
				Check:  is(name+"-2", "true"),
			},
			{
				// Name and switch together, true to false.
				Config:           cfg(name, off),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check:            is(name, "false"),
			},
			{
				Config: cfg(name, on),
				Check:  is(name, "true"),
			},
			{
				// In the configuration: a change in the interface is put back.
				PreConfig:        outside(false),
				Config:           cfg(name, on),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check:            is(name, "true"),
			},
			{
				// Taken out of the configuration: it stays as it was.
				Config:           cfg(name, ""),
				ConfigPlanChecks: planned(plancheck.ResourceActionNoop),
				Check:            is(name, "true"),
			},
		},
	})
}

func TestAccServiceAccountAndKey(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	cfg := func(saRole, keyName string) string {
		return fmt.Sprintf(`
resource "downbeat_service_account" "sa" {
  name = %[1]q
  role = %[2]q
}

resource "downbeat_api_key" "k" {
  service_account_id = downbeat_service_account.sa.id
  name               = %[3]q
}`, name, saRole, keyName)
	}
	var firstKey string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg("editor", "ci"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_service_account.sa", "id", regexp.MustCompile(`^sa_`)),
					resource.TestMatchResourceAttr("downbeat_api_key.k", "id", regexp.MustCompile(`^key_`)),
					resource.TestMatchResourceAttr("downbeat_api_key.k", "secret", regexp.MustCompile(`^dbk_`)),
					resource.TestCheckResourceAttr("downbeat_api_key.k", "role", "editor"),
					func(s *terraform.State) error {
						firstKey = s.RootModule().Resources["downbeat_api_key.k"].Primary.ID
						return nil
					},
				),
			},
			{
				ResourceName:      "downbeat_service_account.sa",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName: "downbeat_api_key.k",
				ImportState:  true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					r := s.RootModule().Resources["downbeat_api_key.k"].Primary
					return r.Attributes["service_account_id"] + "/" + r.ID, nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
			{
				// Lowering the role changes the service account in place;
				// a new key name replaces the key.
				Config: cfg("viewer", "ci-2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_service_account.sa", "role", "viewer"),
					resource.TestCheckResourceAttr("downbeat_api_key.k", "name", "ci-2"),
					resource.TestCheckResourceAttr("downbeat_api_key.k", "role", "viewer"),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources["downbeat_api_key.k"].Primary.ID; id == firstKey {
							return fmt.Errorf("renaming kept key %s", id)
						}
						return nil
					},
				),
			},
			{
				// A key higher than its service account is refused.
				Config: cfg("viewer", "ci-2") + `
resource "downbeat_api_key" "too_high" {
  service_account_id = downbeat_service_account.sa.id
  name               = "too high"
  role               = "admin"
}`,
				ExpectError: regexp.MustCompile(`422`),
			},
		},
	})
}

func TestAccMe(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `data "downbeat_me" "me" {}`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.downbeat_me.me", "kind", "service_account"),
				resource.TestCheckResourceAttr("data.downbeat_me.me", "role", "admin"),
				resource.TestMatchResourceAttr("data.downbeat_me.me", "key_id", regexp.MustCompile(`^key_`)),
			),
		}},
	})
}

func TestAccChannelNtfyAndPushover(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	topic := acctest.RandStringFromCharSet(12, acctest.CharSetAlphaNum)
	userKey := acctest.RandStringFromCharSet(30, acctest.CharSetAlphaNum)
	appToken := acctest.RandStringFromCharSet(30, acctest.CharSetAlphaNum)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "downbeat_channel" "ntfy" {
  kind  = "ntfy"
  url   = "https://ntfy.sh/tf-acc-%[2]s"
  token = "tk_%[2]s"
  name  = "%[1]s ntfy"
}

resource "downbeat_channel" "pushover" {
  kind     = "pushover"
  user_key = %[3]q
  token    = %[4]q
}

resource "downbeat_check" "c" {
  name             = %[1]q
  interval_seconds = 3600
  channel_ids      = [downbeat_channel.ntfy.id, downbeat_channel.pushover.id]
}`, name, topic, userKey, appToken),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_channel.ntfy", "target", "ntfy.sh/…"),
					resource.TestCheckNoResourceAttr("downbeat_channel.ntfy", "signing_secret"),
					resource.TestCheckResourceAttr("downbeat_channel.pushover", "name", "Pushover"),
					resource.TestCheckResourceAttr("downbeat_channel.pushover", "target", "user "+userKey[:4]+"…"),
					resource.TestCheckResourceAttr("downbeat_check.c", "channel_ids.#", "2"),
				),
			},
			{
				ResourceName:            "downbeat_channel.pushover",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_key", "token"},
			},
		},
	})
}

func TestAccChannelInvalid(t *testing.T) {
	for _, tc := range []struct{ cfg, err string }{
		{`kind = "pushover"
  url = "https://example.com/x"
  user_key = "abc"`, `takes user_key, not url`},
		{`kind = "pushover"`, `needs user_key`},
		{`kind = "webhook"`, `needs url`},
		{`kind = "slack"
  url = "https://hooks.slack.com/services/T/B/x"
  token = "x"`, `Only ntfy and pushover channels take a token`},
		{`kind = "ntfy"
  url = "https://ntfy.sh/x"
  user_key = "x"`, `Only pushover channels take user_key`},
	} {
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { preCheck(t) },
			ProtoV6ProviderFactories: protoV6Factories,
			Steps: []resource.TestStep{{
				Config:      "resource \"downbeat_channel\" \"x\" {\n  " + tc.cfg + "\n}",
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(tc.err),
			}},
		})
	}
}
