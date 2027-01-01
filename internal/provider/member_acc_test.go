package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// Acceptance tests for people. They send invites and take people out of the
// account, so unlike the others they run only against a Downbeat on this
// machine (see onlyLocal), and only with addresses at reserved domains.

// onlyLocal skips the test unless DOWNBEAT_BASE_URL is a Downbeat on this
// machine, and returns a client for it.
func onlyLocal(t *testing.T) *client.Client {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance tests run with TF_ACC=1")
	}
	preCheck(t)
	base := os.Getenv("DOWNBEAT_BASE_URL")
	if err := isLocal(base); err != nil {
		t.Skipf("sends emails, changes people's access or renames the account, so it runs only against a Downbeat on this machine: %v", err)
	}
	return client.New(base, os.Getenv("DOWNBEAT_API_KEY"), "test")
}

// isLocal returns why base is not a Downbeat on this machine. Its address has
// to be a loopback one, and so does the address the server itself gives in
// its API description: behind a tunnel to another machine, that differs.
func isLocal(base string) error {
	loopback := func(address string) error {
		u, err := url.Parse(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(u.Hostname()); u.Hostname() == "localhost" || ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("%q is not a loopback address", address)
	}
	if err := loopback(base); err != nil {
		return err
	}
	res, err := http.Get(strings.TrimRight(base, "/") + "/api/v1/openapi.json")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var api struct{ Servers []struct{ URL string } }
	if err := json.NewDecoder(res.Body).Decode(&api); err != nil {
		return err
	}
	if len(api.Servers) == 0 {
		return fmt.Errorf("%s does not say what its address is", base)
	}
	for _, s := range api.Servers {
		if err := loopback(s.URL); err != nil {
			return fmt.Errorf("the server at %s says that it is somewhere else: %w", base, err)
		}
	}
	return nil
}

func TestIsLocal(t *testing.T) {
	serve := func(body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	for _, tc := range []struct {
		name, base string
		want       bool
	}{
		{"local", serve(`{"servers":[{"url":"http://localhost:8080"}]}`), true},
		{"a tunnel to production", serve(`{"servers":[{"url":"https://api.downbeat.sh"}]}`), false},
		{"does not say", serve(`{}`), false},
		{"not Downbeat", serve(`hello`), false},
		{"production", client.DefaultBaseURL, false},
		{"a name that starts like it", "http://localhost.example.com", false},
		{"another machine", "http://192.0.2.1:8080", false},
		{"nothing", "", false},
	} {
		if err := isLocal(tc.base); (err == nil) != tc.want {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// reserved reports whether nobody can have the address (RFC 2606).
func reserved(email string) bool {
	return strings.HasSuffix(email, "@example.com") || strings.HasSuffix(email, ".test")
}

// makeRoom frees places in an account that seed data filled to the limits:
// one of a member and n of invites. It touches only reserved addresses.
func makeRoom(t *testing.T, c *client.Client, n int) {
	t.Helper()
	const maxMembers, maxInvites = 100, 20
	ctx := context.Background()
	members, err := c.ListMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if len(members) >= maxMembers && m.Role == "viewer" && reserved(m.Email) {
			if err := c.RemoveMember(ctx, m.ID); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	invites, err := c.ListInvites(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tooMany := len(invites) - (maxInvites - n)
	for _, i := range invites {
		if tooMany > 0 && reserved(i.Email) {
			if err := c.CancelInvite(ctx, i.ID); err != nil {
				t.Fatal(err)
			}
			tooMany--
		}
	}
	if tooMany > 0 {
		t.Fatalf("no room for %d invites: too many wait for addresses that may be real", n)
	}
}

// access is what the address has now, without Terraform.
func access(t *testing.T, c *client.Client, email string) person {
	t.Helper()
	p, err := (&memberResource{client: c}).find(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func memberConfig(email, role string) string {
	return fmt.Sprintf("resource \"downbeat_member\" \"m\" {\n  email = %q\n  role  = %q\n}", email, role)
}

func memberImport(id string) string {
	return fmt.Sprintf("import {\n  to = downbeat_member.m\n  id = %q\n}\n", id)
}

func memberAction(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("downbeat_member.m", a)}}
}

func memberID(s *terraform.State) string {
	return s.RootModule().Resources["downbeat_member.m"].Primary.ID
}

func TestAccMemberInvite(t *testing.T) {
	c := onlyLocal(t)
	makeRoom(t, c, 1)
	email := "TF-Acc-" + acctest.RandStringFromCharSet(12, acctest.CharSetAlphaNum) + "@example.com"
	var first string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy: func(*terraform.State) error {
			if access(t, c, email) != (person{}) {
				return fmt.Errorf("%s still has access or an invite", email)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: memberConfig(email, "viewer"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("downbeat_member.m", "id", regexp.MustCompile(`^inv_`)),
					resource.TestCheckResourceAttr("downbeat_member.m", "email", email),
					resource.TestCheckResourceAttr("downbeat_member.m", "status", "invited"),
					resource.TestCheckResourceAttrSet("downbeat_member.m", "expires_at"),
					func(s *terraform.State) error { first = memberID(s); return nil },
				),
			},
			{
				// A second resource for the same person.
				Config: memberConfig(email, "viewer") + "\n" +
					strings.Replace(memberConfig(strings.ToLower(email), "admin"), `"m"`, `"again"`, 1),
				ExpectError: regexp.MustCompile(`is\s+invited\s+already,\s+with\s+the\s+role\s+viewer`),
			},
			{
				ResourceName:      "downbeat_member.m",
				ImportState:       true,
				ImportStateId:     email,
				ImportStateVerify: true,
				// The 7 days start anew when the email goes out, a moment later.
				ImportStateVerifyIgnore: []string{"expires_at"},
			},
			{
				Config:           memberConfig(email, "editor"),
				ConfigPlanChecks: memberAction(plancheck.ResourceActionUpdate),
				Check: func(s *terraform.State) error {
					p := access(t, c, email)
					if p.invite == nil || p.invite.Role != "editor" || p.invite.ID == first || p.invite.ID != memberID(s) {
						return fmt.Errorf("after the change of role: %+v, state %s, before %s", p.invite, memberID(s), first)
					}
					return nil
				},
			},
			{
				// Cancelled in the interface.
				PreConfig: func() {
					if err := c.CancelInvite(context.Background(), access(t, c, email).invite.ID); err != nil {
						t.Fatal(err)
					}
				},
				Config:           memberConfig(email, "editor"),
				ConfigPlanChecks: memberAction(plancheck.ResourceActionCreate),
				Check:            resource.TestCheckResourceAttr("downbeat_member.m", "status", "invited"),
			},
			{
				// One address gets 3 invites a day, so the API refuses this one
				// after the one before it is cancelled.
				Config:      memberConfig(email, "admin"),
				ExpectError: regexp.MustCompile(`the\s+invite\s+with\s+the\s+old\s+role\s+is\s+cancelled`),
			},
			{
				// Terraform knows that no invite waits.
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				RefreshPlanChecks: resource.RefreshPlanChecks{PostRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("downbeat_member.m", plancheck.ResourceActionCreate)}},
			},
		},
	})
}

// Nobody can accept an invite here, so a member has to be there already.
func TestAccMemberThereAlready(t *testing.T) {
	c := onlyLocal(t)
	members, err := c.ListMembers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var m client.Member
	for _, x := range members {
		if x.Role == "viewer" && reserved(x.Email) {
			m = x
		}
	}
	if m.ID == "" {
		t.Skip("the account has no viewer with a reserved address; seed the portal")
	}
	same := resource.TestCheckResourceAttr("downbeat_member.m", "id", m.ID)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy: func(*terraform.State) error {
			if access(t, c, m.Email) != (person{}) {
				return fmt.Errorf("%s is still a member", m.Email)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config:      memberConfig(m.Email, "editor"),
				ExpectError: regexp.MustCompile(`is\s+a\s+member\s+already,\s+with\s+the\s+role\s+viewer`),
			},
			{
				PreConfig: func() {
					if got := access(t, c, m.Email).member; got == nil || got.Role != "viewer" {
						t.Fatalf("after the refusal the API has %+v", got)
					}
				},
				// Imported, in another case, and the plan shows the new role.
				Config:           memberImport(strings.ToUpper(m.Email)) + memberConfig(m.Email, "editor"),
				ConfigPlanChecks: memberAction(plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same,
					resource.TestCheckResourceAttr("downbeat_member.m", "status", "active"),
					resource.TestCheckNoResourceAttr("downbeat_member.m", "expires_at"),
					func(*terraform.State) error {
						if got := access(t, c, m.Email).member; got == nil || got.Role != "editor" {
							return fmt.Errorf("the API has %+v", got)
						}
						return nil
					}),
			},
			{
				ResourceName:      "downbeat_member.m",
				ImportState:       true,
				ImportStateId:     m.Email,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccMemberLastAdmin(t *testing.T) {
	c := onlyLocal(t)
	ctx := context.Background()
	members, err := c.ListMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var admins []client.Member
	for _, m := range members {
		if m.Role == "admin" {
			if !reserved(m.Email) {
				t.Skip("an admin of this account may be a real person")
			}
			admins = append(admins, m)
		}
	}
	if len(admins) == 0 {
		t.Fatal("no admins")
	}
	others, last := admins[:len(admins)-1], admins[len(admins)-1]
	set := func(role string) {
		for _, m := range others {
			if _, err := c.UpdateMember(ctx, m.ID, role); err != nil {
				t.Errorf("%s: %v", m.Email, err)
			}
		}
	}
	t.Cleanup(func() { set("admin") })
	set("viewer")
	only := regexp.MustCompile(`only\s+admin`)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories,
		CheckDestroy: func(*terraform.State) error {
			if m := access(t, c, last.Email).member; m == nil || m.Role != "admin" {
				return fmt.Errorf("%s is %+v, want an admin still", last.Email, m)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{Config: memberImport(last.Email) + memberConfig(last.Email, "admin")},
			{Config: memberConfig(last.Email, "editor"), ExpectError: only},
			{Config: memberConfig(last.Email, "admin"), Destroy: true, ExpectError: only},
			{
				// Handed back without removing them.
				Config: "removed {\n  from = downbeat_member.m\n  lifecycle {\n    destroy = false\n  }\n}",
			},
		},
	})
}
