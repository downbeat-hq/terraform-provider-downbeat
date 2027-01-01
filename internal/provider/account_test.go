package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// fakeAccount stands in for the account of a key.
type fakeAccount struct {
	name, role string
	keeps      func(string) string // the name as kept, if not as sent
	writes     int
}

func (f *fakeAccount) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/me":
		_ = json.NewEncoder(w).Encode(map[string]string{"account": f.name, "role": f.role, "kind": "service_account"})
	case "PATCH /api/v1/account":
		f.writes++
		if f.role != "admin" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"this needs the admin role"}`))
			return
		}
		var in struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.name = in.Name
		if f.keeps != nil {
			f.name = f.keeps(in.Name)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"name": f.name})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func named(name string) map[string]any { return map[string]any{"name": name} }

func TestAccount(t *testing.T) {
	// Two providers side by side, each with the key of an account of its own.
	a, b := &fakeAccount{name: "sam@example.com", role: "admin"}, &fakeAccount{name: "other", role: "admin"}
	tfA, tfB := newResourceTF(t, "downbeat_account", a), newResourceTF(t, "downbeat_account", b)
	tfA.apply(named("Acme"))
	tfB.apply(named("Acme staging"))
	if a.name != "Acme" || b.name != "Acme staging" {
		t.Fatalf("renamed to %q and %q", a.name, b.name)
	}

	tfA.refresh()
	if tfA.apply(named("Acme")) {
		t.Fatal("nothing changed, and the plan is not empty")
	}
	a.name = "Renamed" // in the interface
	tfA.refresh()
	tfA.want("drift", named("Renamed"))
	tfA.apply(named("Acme"))
	if a.name != "Acme" {
		t.Fatalf("not put back: %q", a.name)
	}

	a.writes = 0
	null := tfA.encode(tftypes.NewValue(tfA.typ, nil))
	plan, err := tfA.srv.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{TypeName: "downbeat_account",
		PriorState: tfA.encode(tfA.state), ProposedNewState: null, Config: null})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Diagnostics) != 1 || plan.Diagnostics[0].Severity != tfprotov6.DiagnosticSeverityWarning || !strings.Contains(plan.Diagnostics[0].Detail, "not deleted") {
		t.Fatalf("the plan to destroy says %q", problems(plan.Diagnostics))
	}
	if p := tfA.destroy(); p != "" || !tfA.state.IsNull() {
		t.Fatalf("destroy: %q, %s", p, tfA.state)
	}
	if a.name != "Acme" || a.writes != 0 {
		t.Fatalf("destroying changed the account: %q, %d writes", a.name, a.writes)
	}
}

func TestAccountLowerRole(t *testing.T) {
	api := &fakeAccount{name: "Acme", role: "editor"}
	tf := newResourceTF(t, "downbeat_account", api)
	if p := tf.importID("Acme"); p != "" {
		t.Fatal(p)
	}
	if tf.apply(named("Acme")) {
		t.Fatal("not an empty plan")
	}
	if _, p := tf.try(named("Other")); !strings.Contains(p, "could not rename the account") || !strings.Contains(p, "admin role") {
		t.Fatalf("change: %q", p)
	}
	tf.want("refused", named("Acme"))
}

func TestAccountImport(t *testing.T) {
	api := &fakeAccount{name: "Acme", role: "admin"}
	tf := newResourceTF(t, "downbeat_account", api)
	if p := tf.importID("Acme"); p != "" {
		t.Fatal(p)
	}
	tf.want("imported", named("Acme"))
	for _, id := range []string{"acme", "Acme staging", "1"} {
		if p := tf.importID(id); !strings.Contains(p, fmt.Sprintf(`is called "Acme", not %q`, id)) {
			t.Errorf("%s: %q", id, p)
		}
	}
	if api.writes != 0 {
		t.Fatal("importing changed the account")
	}
}

func TestAccountName(t *testing.T) {
	api := &fakeAccount{name: "Acme", role: "admin"}
	tf := newResourceTF(t, "downbeat_account", api)
	// Spaces as Unicode has them, and joiners at the ends: Downbeat cuts them
	// off, or makes them plain ones, or refuses the name.
	for _, name := range []string{"", " ", " a", "a ", "a\t", "a\n", "\va", "a\u0085", "\u00a0a", "a\u2003", "a\u2028", "a\u3000", "Ac\u00a0me", "日本\u3000語", "a\nb", "a\tb", "a\u2028b", "\u200dAcme", "Acme\u200d", "\u200cAcme", "Acme\u200c", strings.Repeat("é", 101)} {
		if tf.invalid(named(name)) == "" {
			t.Errorf("%q is taken", name)
		}
	}
	for _, name := range []string{"a", "Acme – Ops & co", "日本 語", "Ac  me", "👩\u200d💻 team", strings.Repeat("é", 100)} {
		if p := tf.invalid(named(name)); p != "" {
			t.Errorf("%q: %s", name, p)
		}
	}

}

// Downbeat keeps another name than it was sent.
func TestAccountNameKeptOtherwise(t *testing.T) {
	api := &fakeAccount{name: "Before", role: "admin", keeps: func(s string) string { return strings.ReplaceAll(s, "&", "and") }}
	tf := newResourceTF(t, "downbeat_account", api)
	const says = `now called "Ops and co", not "Ops & co"`
	if _, p := tf.try(named("Ops & co")); !strings.Contains(p, says) || !tf.state.IsNull() {
		t.Fatalf("create: %q, %s", p, tf.state)
	}

	tf.apply(named("Acme"))
	if _, p := tf.try(named("Ops & co")); !strings.Contains(p, says) {
		t.Fatalf("update: %q", p)
	}
	tf.want("right after the update that failed", named("Ops and co"))
	if tf.apply(named("Ops and co")) {
		t.Fatal("written as kept, and the plan is not empty")
	}
}

// The name can come from another resource, and is unknown until that is made.
func TestAccountNameUnknown(t *testing.T) {
	tf := newResourceTF(t, "downbeat_account", &fakeAccount{name: "Acme", role: "admin"})
	for _, what := range []string{"create", "update"} {
		plan, _ := tf.plan(map[string]any{"name": tftypes.UnknownValue}) // fails on an error or a warning
		if name := tf.attrs(tf.decode(plan.PlannedState))["name"]; name.IsKnown() {
			t.Fatalf("%s: planned %s", what, name)
		}
		tf.apply(named("Acme"))
	}
}

// Renames the account of the key for a moment. The tests run one after the
// other, so none sees the changed name.
func TestAccAccount(t *testing.T) {
	c := onlyLocal(t)
	ctx := context.Background()
	me, err := c.Me(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if a, err := c.UpdateAccount(ctx, me.Account); err != nil || a.Name != me.Account {
			t.Errorf("the account is not called %q again: %q, %v", me.Account, a.Name, err)
		}
	})
	sa, err := c.CreateServiceAccount(ctx, acctest.RandomWithPrefix("tf-acc"), "editor")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.DeleteServiceAccount(ctx, sa.ID); err != nil {
			t.Error(err)
		}
	})
	editor, err := c.CreateKey(ctx, sa.ID, "editor", "")
	if err != nil {
		t.Fatal(err)
	}

	first, second := acctest.RandomWithPrefix("tf-acc")+" – Ops", acctest.RandomWithPrefix("tf-acc")
	config := func(name string) string {
		return fmt.Sprintf("resource \"downbeat_account\" \"a\" {\n  name = %q\n}\n", name)
	}
	importing := func(name string) string {
		return fmt.Sprintf("import {\n  to = downbeat_account.a\n  id = %q\n}\n", name)
	}
	asEditor := fmt.Sprintf("provider \"downbeat\" {\n  api_key = %q\n}\n", editor.Secret)
	is := func(name string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if me, err := c.Me(ctx); err != nil || me.Account != name {
				return fmt.Errorf("the account is called %q, want %q (%v)", me.Account, name, err)
			}
			return nil
		}
	}
	plans := func(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("downbeat_account.a", a)}}
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy:             is(first), // and not the old name
		Steps: []resource.TestStep{
			{Config: config(first), ConfigPlanChecks: plans(plancheck.ResourceActionCreate), Check: is(first)},
			{
				ResourceName: "downbeat_account.a", ImportState: true, ImportStateId: first,
				ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name",
			},
		},
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy:             is(second),
		Steps: []resource.TestStep{
			{Config: importing("not "+first) + config(second), ExpectError: regexp.MustCompile(`Another account`)},
			{Config: importing(first) + config(second), ConfigPlanChecks: plans(plancheck.ResourceActionUpdate), Check: is(second)},
			{Config: asEditor + config(second), ConfigPlanChecks: plans(plancheck.ResourceActionNoop)},
			{Config: asEditor + config(first), ExpectError: regexp.MustCompile(`(?s)could not rename the account.*admin`)},
			{
				// Renamed in the interface, and put back.
				PreConfig: func() {
					if err := is(second)(nil); err != nil {
						t.Fatal(err)
					}
					if _, err := c.UpdateAccount(ctx, first); err != nil {
						t.Fatal(err)
					}
				},
				Config: config(second), ConfigPlanChecks: plans(plancheck.ResourceActionUpdate), Check: is(second),
			},
		},
	})
}
