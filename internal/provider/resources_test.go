package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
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

func TestAccStatusPage(t *testing.T) {
	slug := strings.ToLower(acctest.RandomWithPrefix("tf-acc"))
	cfg := func(slug, extra string) string {
		return fmt.Sprintf(`
resource "downbeat_check" "a" {
  name             = "%[1]s a"
  interval_seconds = 3600
}

resource "downbeat_check" "b" {
  name             = "%[1]s b"
  interval_seconds = 3600
}

resource "downbeat_status_page" "p" {
  slug  = %[1]q
  title = "Acme – jobs"
  %[2]s
}`, slug, extra)
	}
	const ab = `
  description = "Nightly exports."
  checks = [
    { check_id = downbeat_check.a.id, label = "Invoices" },
    { check_id = downbeat_check.b.id },
  ]`
	const ba = `
  checks = [
    { check_id = downbeat_check.b.id },
    { check_id = downbeat_check.a.id, label = "Bills" },
  ]`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(slug, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_status_page.p", "id", regexp.MustCompile(`^sp_`)),
					resource.TestMatchResourceAttr("downbeat_status_page.p", "url", regexp.MustCompile(`^https?://.+/status/`+slug+`$`)),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "description", ""),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "checks.#", "0"),
				),
			},
			{
				Config: cfg(slug, ab),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_status_page.p", "description", "Nightly exports."),
					resource.TestCheckResourceAttrPair("downbeat_status_page.p", "checks.0.check_id", "downbeat_check.a", "id"),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "checks.0.label", "Invoices"),
					resource.TestCheckResourceAttrPair("downbeat_status_page.p", "checks.1.check_id", "downbeat_check.b", "id"),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "checks.1.label", ""),
				),
			},
			{
				ResourceName:      "downbeat_status_page.p",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Another order, label and address, in place.
				Config: cfg(slug+"-2", ba),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("downbeat_status_page.p", plancheck.ResourceActionUpdate)}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_status_page.p", "url", regexp.MustCompile(`/status/`+slug+`-2$`)),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "description", ""),
					resource.TestCheckResourceAttrPair("downbeat_status_page.p", "checks.0.check_id", "downbeat_check.b", "id"),
					resource.TestCheckResourceAttr("downbeat_status_page.p", "checks.1.label", "Bills"),
				),
			},
			{
				Config: cfg(slug+"-2", `checks = [{ check_id = downbeat_check.a.id }, { check_id = downbeat_check.a.id, label = "again" }]`),
				// The API says why.
				ExpectError: regexp.MustCompile(`listed\s+twice`),
			},
		},
	})
}

func TestAccCheckEmail(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	cfg := func(extra string) string {
		return fmt.Sprintf(`
resource "downbeat_check" "c" {
  name             = %q
  interval_seconds = 3600
  alert_emails     = ["tf-acc@example.com"]
  %s
}

data "downbeat_check" "c" {
  id = downbeat_check.c.id
}`, name, extra)
	}
	var id string
	// outside sets the keywords as someone in the interface would.
	outside := func(k client.EmailKeywords) func() {
		return func() {
			c := client.New(os.Getenv("DOWNBEAT_BASE_URL"), os.Getenv("DOWNBEAT_API_KEY"), "test")
			if _, err := c.UpdateCheck(context.Background(), id, client.CheckPatch{EmailKeywords: &k}); err != nil {
				t.Fatal(err)
			}
		}
	}
	planned := func(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("downbeat_check.c", a)}}
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					// Nobody has confirmed the address.
					resource.TestCheckTypeSetElemAttr("downbeat_check.c", "unconfirmed_emails.*", "tf-acc@example.com"),
					resource.TestCheckNoResourceAttr("downbeat_check.c", "email_keywords.fail"),
					resource.TestCheckResourceAttr("data.downbeat_check.c", "email_keywords.fail.#", "0"),
					func(s *terraform.State) error {
						c := s.RootModule().Resources["downbeat_check.c"].Primary
						id = c.ID
						// Only where ping by email is on.
						if a, ok := c.Attributes["email_address"]; ok && !strings.Contains(a, "@") {
							return fmt.Errorf("email_address = %q", a)
						}
						return nil
					},
				),
			},
			{
				// Not in the configuration: what the interface set stays.
				PreConfig:        outside(client.EmailKeywords{Success: []string{"ok"}, Fail: []string{}, Start: []string{}}),
				Config:           cfg(""),
				ConfigPlanChecks: planned(plancheck.ResourceActionNoop),
				Check:            resource.TestCheckTypeSetElemAttr("downbeat_check.c", "email_keywords.success.*", "ok"),
			},
			{
				Config:           cfg(`email_keywords = { fail = ["failed", "error"], start = ["started"] }`),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr("downbeat_check.c", "email_keywords.success"),
					resource.TestCheckResourceAttr("downbeat_check.c", "email_keywords.fail.#", "2"),
					resource.TestCheckTypeSetElemAttr("data.downbeat_check.c", "email_keywords.start.*", "started"),
				),
			},
			{
				ResourceName:            "downbeat_check.c",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"status"},
			},
			{
				// In the configuration: a change in the interface is put back.
				PreConfig:        outside(client.EmailKeywords{Success: []string{"ok"}, Fail: []string{}, Start: []string{}}),
				Config:           cfg(`email_keywords = { fail = ["failed"] }`),
				ConfigPlanChecks: planned(plancheck.ResourceActionUpdate),
				Check:            resource.TestCheckResourceAttr("data.downbeat_check.c", "email_keywords.success.#", "0"),
			},
			{
				Config: cfg(`email_keywords = {}`),
				Check:  resource.TestCheckResourceAttr("data.downbeat_check.c", "email_keywords.fail.#", "0"),
			},
		},
	})
}

func TestAccCluster(t *testing.T) {
	name := strings.ToLower(acctest.RandomWithPrefix("tf-acc"))
	// call is for what only the Kubernetes agent does.
	call := func(method, path, body string) (out struct{ Cluster struct{ ID string } }) {
		req, err := http.NewRequest(method, strings.TrimRight(os.Getenv("DOWNBEAT_BASE_URL"), "/")+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+os.Getenv("DOWNBEAT_API_KEY"))
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, b)
		}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			preCheck(t)
			id := call("POST", "/api/v1/agent/sync", `{"cluster":"`+name+`","agent_version":"0.0.1","namespaces":["tf-acc"],"cronjobs":[
				{"namespace":"tf-acc","name":"good","schedule":"0 3 * * *"},{"namespace":"tf-acc","name":"odd","schedule":"never"}]}`).Cluster.ID
			t.Cleanup(func() { call("DELETE", "/api/v1/clusters/"+id, "") })
		},
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
data "downbeat_cluster" "by_name" {
  name = %q
}

data "downbeat_cluster" "by_id" {
  id = data.downbeat_cluster.by_name.id
}`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "name", name),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agent_version", "0.0.1"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "checks", "1"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agents.#", "1"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agents.0.namespaces.0", "tf-acc"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agents.0.state", "reporting"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agents.0.skipped_count", "1"),
					resource.TestCheckResourceAttr("data.downbeat_cluster.by_id", "agents.0.skipped.0.name", "odd"),
					resource.TestCheckResourceAttrSet("data.downbeat_cluster.by_id", "agents.0.skipped.0.reason"),
				),
			},
			{
				Config:      `data "downbeat_cluster" "x" { name = "tf-acc-no-such-cluster" }`,
				ExpectError: regexp.MustCompile(`No cluster is named`),
			},
		},
	})
}
