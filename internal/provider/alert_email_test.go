package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// fakeAddresses stands in for the addresses that checks alert. As in the API,
// one that no check alerts and whose run details are off counts as gone, and
// comes back under the same id.
type fakeAddresses struct {
	all    []*client.AlertEmail
	writes []string
	before func() // what others do just before the next change
}

func listed(a *client.AlertEmail) bool { return a.Checks > 0 || a.IncludeRunDetails }

func (f *fakeAddresses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/alert-emails")
	if r.Method == http.MethodGet && path == "" {
		out := []*client.AlertEmail{}
		for _, a := range f.all {
			if listed(a) {
				out = append(out, a)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"alert_emails": out})
		return
	}
	var in struct {
		On *bool `json:"include_run_details"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.writes = append(f.writes, fmt.Sprintf("%s %s %v", r.Method, path, in.On != nil && *in.On))
	if f.before != nil {
		f.before()
		f.before = nil
	}
	for _, a := range f.all {
		if r.Method == http.MethodPatch && path == fmt.Sprintf("/%d", a.ID) && listed(a) && in.On != nil {
			a.IncludeRunDetails = *in.On
			_ = json.NewEncoder(w).Encode(a)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"error":"alert email address not found"}`))
}

func (f *fakeAddresses) sent(t *testing.T, what string, want ...string) {
	t.Helper()
	if !slices.Equal(f.writes, want) {
		t.Fatalf("%s: sent %q, want %q", what, f.writes, want)
	}
	f.writes = nil
}

// ops has the address 7, which this many checks alert.
func ops(checks int, on bool) (*fakeAddresses, *client.AlertEmail) {
	a := &client.AlertEmail{ID: 7, Email: "ops@example.com", Confirmed: true, Checks: checks, IncludeRunDetails: on}
	return &fakeAddresses{all: []*client.AlertEmail{{ID: 3, Email: "dev@example.com", Checks: 1}, a}}, a
}

func runDetails(on bool) map[string]any {
	return map[string]any{"email": "ops@example.com", "include_run_details": on}
}

func settled(t *testing.T, tf *resourceTF, what string, config map[string]any) {
	t.Helper()
	tf.refresh()
	if tf.apply(config) {
		t.Fatalf("%s: the next plan is not empty", what)
	}
}

func TestAlertEmail(t *testing.T) {
	api, a := ops(2, false)
	tf := newResourceTF(t, "downbeat_alert_email", api)
	tf.apply(runDetails(true))
	api.sent(t, "on", "PATCH /7 true")
	tf.want("on", map[string]any{"id": 7, "confirmed": true, "checks": 2, "include_run_details": true})
	settled(t, tf, "on", runDetails(true))

	a.IncludeRunDetails = false // in the interface
	tf.refresh()
	tf.apply(runDetails(true))
	api.sent(t, "put back", "PATCH /7 true")

	// The last check drops it: the run details keep it.
	a.Checks = 0
	settled(t, tf, "no check", runDetails(true))
	tf.want("no check", map[string]any{"id": 7, "checks": 0})
	a.Checks = 1

	tf.apply(runDetails(false))
	api.sent(t, "off", "PATCH /7 false")
	tf.want("off", map[string]any{"id": 7, "checks": 1, "include_run_details": false})
	settled(t, tf, "off", runDetails(false))

	// Set already: nothing to send.
	tf = newResourceTF(t, "downbeat_alert_email", api)
	tf.apply(runDetails(false))
	api.sent(t, "off already")
}

// Off needs no address, so it stays settled when the last check drops it.
func TestAlertEmailOffAndGone(t *testing.T) {
	gone := map[string]any{"id": nil, "confirmed": nil, "checks": 0, "include_run_details": false}

	api, a := ops(0, false)
	tf := newResourceTF(t, "downbeat_alert_email", api)
	tf.apply(runDetails(false))
	tf.want("new", gone)
	settled(t, tf, "new", runDetails(false))
	a.Checks = 1
	settled(t, tf, "a check alerts it", runDetails(false))
	tf.want("a check alerts it", map[string]any{"id": 7, "checks": 1})
	a.Checks = 0
	settled(t, tf, "dropped", runDetails(false))
	tf.want("dropped", gone)
	api.sent(t, "off")

	// The check drops it in the apply that switches them off.
	api, _ = ops(0, true)
	tf = newResourceTF(t, "downbeat_alert_email", api)
	tf.apply(runDetails(true))
	tf.apply(runDetails(false))
	api.sent(t, "both", "PATCH /7 false")
	tf.want("both", gone)
	settled(t, tf, "both", runDetails(false))
}

func TestAlertEmailNotListed(t *testing.T) {
	refused := func(tf *resourceTF, what string) {
		t.Helper()
		_, p := tf.try(runDetails(true))
		for _, want := range []string{"No check alerts ops@example.com", "one(downbeat_check.<name>.alert_emails)", "depends_on"} {
			if !strings.Contains(p, want) {
				t.Fatalf("%s: %q lacks %q", what, p, want)
			}
		}
	}
	api, a := ops(0, false)
	tf := newResourceTF(t, "downbeat_alert_email", api)
	refused(tf, "create")
	if !tf.state.IsNull() {
		t.Fatalf("in the state: %s", tf.state)
	}

	tf.apply(runDetails(false))
	refused(tf, "update")
	tf.want("update", map[string]any{"include_run_details": false})
	api.sent(t, "refused")

	// It goes between the look and the change.
	a.Checks = 1
	api.before = func() { a.Checks = 0 }
	refused(tf, "meanwhile")

	// Gone while it should be on: made again once a check alerts it.
	a.Checks = 1
	tf.apply(runDetails(true))
	a.Checks, a.IncludeRunDetails = 0, false
	tf.refresh()
	if !tf.state.IsNull() {
		t.Fatalf("gone, and in the state: %s", tf.state)
	}
	refused(tf, "gone")
	a.Checks = 1
	tf.apply(runDetails(true))
	tf.want("back", map[string]any{"id": 7, "include_run_details": true})
}

func TestAlertEmailDestroy(t *testing.T) {
	for _, tc := range []struct {
		what  string
		after func(*fakeAddresses, *client.AlertEmail) // it was made
		sent  []string
	}{
		{"in use", func(*fakeAddresses, *client.AlertEmail) {}, []string{"PATCH /7 false"}},
		{"its check was destroyed first", func(_ *fakeAddresses, a *client.AlertEmail) { a.Checks = 0 }, []string{"PATCH /7 false"}},
		{"off already", func(_ *fakeAddresses, a *client.AlertEmail) { a.IncludeRunDetails = false }, nil},
		{"gone", func(_ *fakeAddresses, a *client.AlertEmail) { a.Checks, a.IncludeRunDetails = 0, false }, nil},
		{"goes meanwhile", func(f *fakeAddresses, a *client.AlertEmail) {
			f.before = func() { a.Checks, a.IncludeRunDetails = 0, false }
		}, []string{"PATCH /7 false"}},
	} {
		api, a := ops(1, false)
		tf := newResourceTF(t, "downbeat_alert_email", api)
		tf.apply(runDetails(true))
		api.writes = nil
		tc.after(api, a)
		if p := tf.destroy(); p != "" {
			t.Fatalf("%s: %s", tc.what, p)
		}
		api.sent(t, tc.what, tc.sent...)
		if a.IncludeRunDetails {
			t.Fatalf("%s: still on", tc.what)
		}
	}
}

func TestAlertEmailAddress(t *testing.T) {
	api, _ := ops(1, true)
	tf := newResourceTF(t, "downbeat_alert_email", api)
	if p := tf.importID("Ops@Example.com"); p != "" {
		t.Fatal(p)
	}
	tf.want("imported", map[string]any{"id": 7, "email": "Ops@Example.com", "include_run_details": true})
	tf.apply(runDetails(true)) // fails if it would replace it
	tf.want("another case", map[string]any{"id": 7, "email": "ops@example.com"})
	api.sent(t, "another case")

	plan, _ := tf.plan(map[string]any{"email": "dev@example.com", "include_run_details": true})
	if len(plan.RequiresReplace) != 1 {
		t.Fatalf("another address: replace %v", plan.RequiresReplace)
	}
	if p := tf.importID("nobody@example.com"); p != "" || !tf.state.IsNull() {
		t.Fatalf("nobody: %q, %s", p, tf.state)
	}
	if p := tf.importID("7"); !strings.Contains(p, "by the address itself") {
		t.Fatalf("an id: %q", p)
	}
	if p := tf.invalid(map[string]any{"email": "Ops <ops@example.com>", "include_run_details": true}); !strings.Contains(p, "plain email address") {
		t.Fatalf("with a name: %q", p)
	}
}

// Downbeat mails a new address a link, so this runs only against one on this
// machine.
func TestAccAlertEmail(t *testing.T) {
	c := onlyLocal(t)
	name := strings.ToLower(acctest.RandomWithPrefix("tf-acc"))
	a, b := name+"-a@example.com", name+"-b@example.com"
	check := func(id string, emails ...string) string {
		return fmt.Sprintf("resource \"downbeat_check\" %q {\n  name = \"%s %s\"\n  interval_seconds = 3600\n  alert_emails = [%s]\n}\n",
			id, name, id, strings.Join(emails, ", "))
	}
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	details := func(email string, on bool, more string) string {
		return fmt.Sprintf("resource \"downbeat_alert_email\" \"e\" {\n  email = %s\n  include_run_details = %v\n  %s\n}\n", email, on, more)
	}
	// What the API lists of the two addresses, and whether their details are on.
	lists := func(want map[string]bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			list, err := c.ListAlertEmails(context.Background())
			if err != nil {
				return err
			}
			got := map[string]bool{}
			for _, x := range list {
				if x.Email == a || x.Email == b {
					got[x.Email] = x.IncludeRunDetails
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				return fmt.Errorf("the API lists %v, want %v", got, want)
			}
			return nil
		}
	}
	plans := func(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("downbeat_alert_email.e", action)}}
	}
	const fromX, fromY = "one(downbeat_check.x.alert_emails)", "one(downbeat_check.y.alert_emails)"
	const afterY = "depends_on = [downbeat_check.y]"
	// After every step, the plan has to be empty.
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy:             lists(nil),
		Steps: []resource.TestStep{
			{
				Config:      details(q(a), true, ""),
				ExpectError: regexp.MustCompile(`No check alerts`),
			},
			{
				Config: check("x", q(a)) + details(fromX, true, ""),
				Check: resource.ComposeAggregateTestCheckFunc(lists(map[string]bool{a: true}),
					resource.TestCheckResourceAttr("downbeat_alert_email.e", "checks", "1"),
					resource.TestCheckResourceAttr("downbeat_alert_email.e", "confirmed", "false"),
				),
			},
			{
				ResourceName: "downbeat_alert_email.e", ImportState: true, ImportStateId: strings.ToUpper(a),
				ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "id", ImportStateVerifyIgnore: []string{"email"},
			},
			{
				// The check alerts another address.
				Config:           check("x", q(b)) + details(fromX, true, ""),
				ConfigPlanChecks: plans(plancheck.ResourceActionReplace),
				Check:            lists(map[string]bool{b: true}),
			},
			{
				// The address moves from one check to another.
				Config:           check("x") + check("y", q(b)) + details(fromY, true, ""),
				ConfigPlanChecks: plans(plancheck.ResourceActionNoop),
				Check:            lists(map[string]bool{b: true}),
			},
			{
				// Off, as the last check drops it.
				Config:           check("x") + check("y") + details(q(b), false, afterY),
				ConfigPlanChecks: plans(plancheck.ResourceActionUpdate),
				Check:            lists(nil),
			},
			{
				Config:           check("x") + check("y", q(b)) + details(q(b), true, afterY),
				ConfigPlanChecks: plans(plancheck.ResourceActionUpdate),
				Check:            lists(map[string]bool{b: true}),
			},
			{
				// The check stops alerting it, and the resource goes too.
				Config: check("x") + check("y"),
				Check:  lists(nil),
			},
		},
	})
}
