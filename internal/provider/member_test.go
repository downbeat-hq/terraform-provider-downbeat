package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// fakePeople stands in for the members and invites of an account, with the
// rules of the API that matter here.
type fakePeople struct {
	members []client.Member
	invites []client.Invite
	made    int
	refuse  string   // why the next invite is refused
	writes  []string // what it was told to change

	// What the person does meanwhile: accept after the list of members was
	// read, or just before their invite is cancelled.
	acceptAfterMembers, acceptBeforeCancel bool
}

func (f *fakePeople) accept(email string) {
	for i, inv := range f.invites {
		if inv.Email == email {
			f.invites = slices.Delete(f.invites, i, i+1)
			f.members = append(f.members, client.Member{ID: "mem_" + strings.TrimPrefix(inv.ID, "inv_"), Email: email, Role: inv.Role})
			return
		}
	}
}

func (f *fakePeople) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, why string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": why})
	}
	var in struct{ Email, Role string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	what, id, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	member := slices.IndexFunc(f.members, func(m client.Member) bool { return m.ID == id })
	onlyAdmin := func() bool {
		admins := 0
		for _, m := range f.members {
			if m.Role == "admin" {
				admins++
			}
		}
		return admins == 1 && f.members[member].Role == "admin"
	}
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, strings.Join(strings.Fields(r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/")+" "+in.Email+" "+in.Role), " "))
	}
	switch r.Method + " " + what {
	case "GET members":
		_ = json.NewEncoder(w).Encode(map[string]any{"members": f.members})
		if f.acceptAfterMembers {
			f.acceptAfterMembers = false
			f.accept("sam@example.com")
		}
	case "GET invites":
		_ = json.NewEncoder(w).Encode(map[string]any{"invites": f.invites})
	case "POST invites":
		email := strings.ToLower(in.Email)
		switch {
		case f.refuse != "":
			refuse(http.StatusUnprocessableEntity, f.refuse)
			f.refuse = ""
			return
		case slices.ContainsFunc(f.members, func(m client.Member) bool { return m.Email == email }):
			refuse(http.StatusUnprocessableEntity, "this address is already a member of this account")
			return
		case slices.ContainsFunc(f.invites, func(i client.Invite) bool { return i.Email == email }):
			refuse(http.StatusUnprocessableEntity, "this address is already invited")
			return
		}
		f.made++
		inv := client.Invite{ID: fmt.Sprintf("inv_%d", f.made), Email: email, Role: in.Role}
		inv.ExpiresAt = inv.ExpiresAt.AddDate(2026, 0, f.made)
		f.invites = append(f.invites, inv)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(inv)
	case "DELETE invites":
		if f.acceptBeforeCancel {
			f.acceptBeforeCancel = false
			f.accept("sam@example.com")
		}
		i := slices.IndexFunc(f.invites, func(i client.Invite) bool { return i.ID == id })
		if i < 0 {
			refuse(http.StatusNotFound, "invite not found")
			return
		}
		f.invites = slices.Delete(f.invites, i, i+1)
		w.WriteHeader(http.StatusNoContent)
	case "PATCH members":
		if member < 0 {
			refuse(http.StatusNotFound, "member not found")
			return
		}
		if in.Role != "admin" && onlyAdmin() {
			refuse(http.StatusUnprocessableEntity, "this is the only admin of the account")
			return
		}
		f.members[member].Role = in.Role
		_ = json.NewEncoder(w).Encode(f.members[member])
	case "DELETE members":
		if member < 0 {
			refuse(http.StatusNotFound, "member not found")
			return
		}
		if onlyAdmin() {
			refuse(http.StatusUnprocessableEntity, "this is the only admin of the account")
			return
		}
		f.members = slices.Delete(f.members, member, member+1)
		w.WriteHeader(http.StatusNoContent)
	default:
		refuse(http.StatusNotFound, "no such endpoint")
	}
}

func (f *fakePeople) sent(t *testing.T, what string, want ...string) {
	t.Helper()
	if !slices.Equal(f.writes, want) {
		t.Fatalf("%s: sent %q, want %q", what, f.writes, want)
	}
	f.writes = nil
}

func sam(role string) map[string]any {
	return map[string]any{"email": "sam@example.com", "role": role}
}

func withSam(role string) *fakePeople {
	return &fakePeople{members: []client.Member{
		{ID: "mem_owner", Email: "owner@example.com", Role: "admin"}, {ID: "mem_sam", Email: "sam@example.com", Role: role}}}
}

func TestMemberInvitedThenActive(t *testing.T) {
	api := &fakePeople{members: []client.Member{{ID: "mem_owner", Email: "owner@example.com", Role: "admin"}}}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	api.sent(t, "create", "POST invites sam@example.com viewer")
	tf.want("invited", map[string]any{"id": "inv_1", "status": "invited", "role": "viewer", "expires_at": "2027-01-02T00:00:00Z"})
	tf.refresh()
	if tf.apply(sam("viewer")) {
		t.Fatal("a waiting invite is not an empty plan")
	}

	api.accept("sam@example.com")
	tf.refresh()
	tf.want("accepted", map[string]any{"id": "mem_1", "status": "active", "role": "viewer", "expires_at": nil})
	if tf.apply(sam("viewer")) {
		t.Fatal("accepting the invite is not an empty plan")
	}

	tf.apply(sam("editor"))
	api.sent(t, "a member's role", "PATCH members/mem_1 editor")
	tf.want("a member's role", map[string]any{"id": "mem_1", "status": "active", "role": "editor", "expires_at": nil})

	if p := tf.destroy(); p != "" {
		t.Fatal(p)
	}
	api.sent(t, "destroy", "DELETE members/mem_1")
	if len(api.members) != 1 {
		t.Fatalf("members left: %v", api.members)
	}
}

func TestMemberTakenOver(t *testing.T) {
	api := withSam("viewer")
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	api.sent(t, "same role")
	tf.want("same role", map[string]any{"id": "mem_sam", "status": "active"})

	tf = newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("admin"))
	api.sent(t, "another role", "PATCH members/mem_sam admin")
}

func TestMemberWaitingInviteTakenOver(t *testing.T) {
	api := &fakePeople{invites: []client.Invite{{ID: "inv_old", Email: "sam@example.com", Role: "viewer"}}}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	api.sent(t, "same role")
	tf.want("same role", map[string]any{"id": "inv_old", "status": "invited"})

	tf = newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("editor"))
	api.sent(t, "another role", "DELETE invites/inv_old", "POST invites sam@example.com editor")
}

func TestMemberAddressCase(t *testing.T) {
	api := withSam("viewer")
	tf := newResourceTF(t, "downbeat_member", api)
	written := map[string]any{"email": "Sam@Example.com", "role": "viewer"}
	tf.apply(written)
	tf.refresh()
	tf.want("as written", map[string]any{"id": "mem_sam", "email": "Sam@Example.com"})
	if tf.apply(written) {
		t.Fatal("case alone is not an empty plan")
	}
	tf.apply(sam("viewer")) // fails if it would replace the member
	api.sent(t, "only the case changed")

	plan, _ := tf.plan(map[string]any{"email": "alex@example.com", "role": "viewer"})
	if len(plan.RequiresReplace) != 1 {
		t.Fatalf("another address: replace %v", plan.RequiresReplace)
	}
}

func TestMemberInviteRoleChange(t *testing.T) {
	api := &fakePeople{}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	tf.apply(sam("editor")) // fails if it would replace the resource
	api.sent(t, "role", "POST invites sam@example.com viewer", "DELETE invites/inv_1", "POST invites sam@example.com editor")
	tf.want("role", map[string]any{"id": "inv_2", "status": "invited", "role": "editor", "expires_at": "2027-01-03T00:00:00Z"})

	// The new invite is refused: the state must not claim that one waits.
	api.refuse = "this address has been sent the most invites allowed for a day. Try again tomorrow"
	_, problem := tf.try(sam("admin"))
	if !strings.Contains(problem, "the most invites allowed for a day") || !strings.Contains(problem, "the next apply tries again") {
		t.Fatalf("refused: %s", problem)
	}
	api.writes = nil
	tf.refresh()
	if !tf.state.IsNull() {
		t.Fatalf("still in the state: %s", tf.state)
	}
	tf.apply(sam("admin"))
	api.sent(t, "next apply", "POST invites sam@example.com admin")
}

func TestMemberInviteEnded(t *testing.T) {
	api := &fakePeople{}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	api.invites, api.writes = nil, nil // ran out, or cancelled in the interface
	tf.refresh()
	tf.apply(sam("viewer"))
	api.sent(t, "invited again", "POST invites sam@example.com viewer")

	// Destroying one that is gone already is fine.
	api.invites, api.writes = nil, nil
	if p := tf.destroy(); p != "" {
		t.Fatal(p)
	}
	api.sent(t, "destroy")
}

// The person accepts while Terraform is at work.
func TestMemberAcceptsMeanwhile(t *testing.T) {
	invited := func() (*fakePeople, *resourceTF) {
		api := &fakePeople{}
		tf := newResourceTF(t, "downbeat_member", api)
		tf.apply(sam("viewer"))
		api.writes = nil
		return api, tf
	}

	api, tf := invited()
	api.acceptAfterMembers = true
	tf.refresh()
	tf.want("between the two lists", map[string]any{"id": "mem_1", "status": "active"})

	api, tf = invited()
	api.acceptBeforeCancel = true
	tf.apply(sam("editor"))
	api.sent(t, "role", "DELETE invites/inv_1", "PATCH members/mem_1 editor")
	tf.want("role", map[string]any{"id": "mem_1", "status": "active", "role": "editor"})

	api, tf = invited()
	api.acceptBeforeCancel = true
	if p := tf.destroy(); p != "" {
		t.Fatal(p)
	}
	api.sent(t, "destroy", "DELETE invites/inv_1", "DELETE members/mem_1")
	if len(api.members)+len(api.invites) != 0 {
		t.Fatal("destroyed, and they still have access")
	}
}

func TestMemberDestroyCancelsInvite(t *testing.T) {
	api := &fakePeople{}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("viewer"))
	api.writes = nil
	if p := tf.destroy(); p != "" {
		t.Fatal(p)
	}
	api.sent(t, "destroy", "DELETE invites/inv_1")
}

func TestMemberLastAdmin(t *testing.T) {
	api := &fakePeople{members: []client.Member{{ID: "mem_sam", Email: "sam@example.com", Role: "admin"}}}
	tf := newResourceTF(t, "downbeat_member", api)
	tf.apply(sam("admin"))
	if _, p := tf.try(sam("viewer")); !strings.Contains(p, "this is the only admin of the account") {
		t.Fatalf("role: %q", p)
	}
	tf.want("refused role", map[string]any{"role": "admin", "id": "mem_sam"})
	if p := tf.destroy(); !strings.Contains(p, "this is the only admin of the account") {
		t.Fatalf("destroy: %q", p)
	}
	tf.want("refused destroy", map[string]any{"role": "admin", "id": "mem_sam"})
}

func TestMemberImport(t *testing.T) {
	api := withSam("editor")
	api.invites = []client.Invite{{ID: "inv_9", Email: "alex@example.com", Role: "viewer"}}
	tf := newResourceTF(t, "downbeat_member", api)
	if p := tf.importID("sam@example.com"); p != "" {
		t.Fatal(p)
	}
	tf.want("member", map[string]any{"id": "mem_sam", "role": "editor", "status": "active"})
	if tf.apply(sam("editor")) {
		t.Fatal("not an empty plan after the import")
	}
	if p := tf.importID("alex@example.com"); p != "" {
		t.Fatal(p)
	}
	tf.want("invite", map[string]any{"id": "inv_9", "role": "viewer", "status": "invited"})
	if p := tf.importID("nobody@example.com"); p != "" || !tf.state.IsNull() {
		t.Fatalf("nobody: %q, %s", p, tf.state)
	}
	if p := tf.importID("mem_sam"); !strings.Contains(p, "by email address") {
		t.Fatalf("an id: %q", p)
	}
	api.sent(t, "imports")
}

func TestMemberInvalid(t *testing.T) {
	tf := newResourceTF(t, "downbeat_member", &fakePeople{})
	for _, tc := range []struct{ email, role, want string }{
		{"Sam <sam@example.com>", "viewer", "plain email address"},
		{" sam@example.com", "viewer", "plain email address"},
		{"sam@localhost", "viewer", "plain email address"},
		{"sam@example.com", "owner", "must be one of"},
	} {
		if p := tf.invalid(map[string]any{"email": tc.email, "role": tc.role}); !strings.Contains(p, tc.want) {
			t.Errorf("%s as %s: %q", tc.email, tc.role, p)
		}
	}
}
