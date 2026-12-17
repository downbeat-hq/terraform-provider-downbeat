package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

func TestAccMaintenanceWindow(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	tbilisi := time.FixedZone("+04", 4*3600)
	tomorrow := time.Now().Add(24 * time.Hour).Truncate(time.Minute)
	ts := func(t time.Time) string { return t.Format(time.RFC3339) }
	cfg := func(window string) string {
		return fmt.Sprintf(`
resource "downbeat_check" "c" {
  name             = %q
  interval_seconds = 3600
}

resource "downbeat_maintenance_window" "w" {
%s
}`, name, window)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				// Upcoming, over one check, times given in UTC+4: no diff
				// after the API answers in UTC.
				Config: cfg(fmt.Sprintf(`
  name      = %q
  starts_at = %q
  ends_at   = %q
  check_ids = [downbeat_check.c.id]`, name, ts(tomorrow.In(tbilisi)), ts(tomorrow.Add(time.Hour).In(tbilisi)))),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_maintenance_window.w", "id", regexp.MustCompile(`^mw_`)),
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "state", "upcoming"),
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "all_checks", "false"),
					resource.TestCheckTypeSetElemAttrPair("downbeat_maintenance_window.w", "check_ids.*", "downbeat_check.c", "id"),
				),
			},
			{
				ResourceName:            "downbeat_maintenance_window.w",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"starts_at", "ends_at"}, // same instants, written in UTC
			},
			{
				// Longer, renamed, over every check.
				Config: cfg(fmt.Sprintf(`
  name       = "%s (all)"
  starts_at  = %q
  ends_at    = %q
  all_checks = true`, name, ts(tomorrow.UTC()), ts(tomorrow.Add(3*time.Hour).UTC()))),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "name", name+" (all)"),
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "ends_at", ts(tomorrow.Add(3*time.Hour).UTC())),
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "all_checks", "true"),
					resource.TestCheckResourceAttr("downbeat_maintenance_window.w", "check_ids.#", "0"),
				),
			},
		},
	})
}

// An active window: ended early outside Terraform it is replaced, and
// destroying it ends it, then deletes it.
func TestAccMaintenanceWindowActive(t *testing.T) {
	name := acctest.RandomWithPrefix("tf-acc")
	now := time.Now().UTC().Truncate(time.Second)
	var windowID string
	cfg := fmt.Sprintf(`
resource "downbeat_check" "c" {
  name = %[1]q
  cron = "@daily"
}

resource "downbeat_maintenance_window" "now" {
  name      = %[1]q
  starts_at = %[2]q
  ends_at   = %[3]q
  check_ids = [downbeat_check.c.id]
}`, name, now.Add(-time.Minute).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339))
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_maintenance_window.now", "state", "active"),
					func(s *terraform.State) error {
						windowID = s.RootModule().Resources["downbeat_maintenance_window.now"].Primary.ID
						return nil
					},
				),
			},
			{
				// Ended early outside Terraform: it cannot change any more,
				// so the configuration is met with a new window.
				PreConfig: func() {
					c := client.New(os.Getenv("DOWNBEAT_BASE_URL"), os.Getenv("DOWNBEAT_API_KEY"), "test")
					if _, err := c.EndWindow(context.Background(), windowID); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("downbeat_maintenance_window.now", "state", "active"),
					func(s *terraform.State) error {
						if id := s.RootModule().Resources["downbeat_maintenance_window.now"].Primary.ID; id == windowID {
							return fmt.Errorf("the ended window %s was kept", id)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccMaintenanceWindowInvalid(t *testing.T) {
	for _, tc := range []struct{ body, err string }{
		{`starts_at = "2027-01-10T04:00:00Z"
  ends_at = "2027-01-10T02:00:00Z"`, `ends_at must be after starts_at`},
		{`starts_at = "2027-01-01T00:00:00Z"
  ends_at = "2027-03-01T00:00:00Z"`, `at most 31 days`},
		{`starts_at = "tomorrow"
  ends_at = "2027-03-01T00:00:00Z"`, `RFC3339`},
		{`starts_at = "2027-01-10T02:00:00Z"
  ends_at = "2027-01-10T04:00:00Z"
  all_checks = true
  check_ids = ["x"]`, `not both`},
	} {
		resource.Test(t, resource.TestCase{
			PreCheck:                 func() { preCheck(t) },
			ProtoV6ProviderFactories: protoV6Factories,
			Steps: []resource.TestStep{{
				Config:      "resource \"downbeat_maintenance_window\" \"w\" {\n  name = \"tf-acc invalid\"\n  " + tc.body + "\n}",
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(tc.err),
			}},
		})
	}
	// The API refuses a window that is already over.
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6Factories,
		Steps: []resource.TestStep{{
			Config: `resource "downbeat_maintenance_window" "w" {
  name       = "tf-acc past"
  starts_at  = "2020-01-01T00:00:00Z"
  ends_at    = "2020-01-01T01:00:00Z"
  all_checks = true
}`,
			ExpectError: regexp.MustCompile(`422`),
		}},
	})
}
