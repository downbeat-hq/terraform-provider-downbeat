package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*memberResource)(nil)
	_ resource.ResourceWithImportState = (*memberResource)(nil)
)

func newMemberResource() resource.Resource { return &memberResource{} }

// memberResource is a person's access to the account, whether they have it
// (a member) or have been offered it (an invite). Which of the two it is can
// change at any moment, when the person accepts, so every step looks the
// address up afresh instead of trusting the id in the state.
type memberResource struct{ client *client.Client }

type memberModel struct {
	ID        types.String `tfsdk:"id"`
	Email     types.String `tfsdk:"email"`
	Role      types.String `tfsdk:"role"`
	Status    types.String `tfsdk:"status"`
	ExpiresAt types.String `tfsdk:"expires_at"`
}

func (r *memberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_member"
}

func (r *memberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A person's access to the Downbeat account. Needs an `admin` key.\n\n" +
			"Creating it invites the person: Downbeat emails them a link that works once, for 7 days, and they join when they open it and confirm. " +
			"If the address belongs to a member already, or an invite to it waits, creating it fails and changes nothing. " +
			"Import that person first: the next plan then shows any change of their role before it happens.\n\n" +
			"When an invite ran out or was cancelled in the interface, or the member was removed or left, the next apply invites the person again.\n\n" +
			"~> **This acts on a real person's access.** Destroying the resource, or taking it out of the configuration, removes the member at once, also one who was there before Terraform and was imported, " +
			"or cancels their invite. To stop managing someone without removing them, " +
			"use a `removed` block with `destroy = false`, or `terraform state rm`.\n\n" +
			"An account always has an admin: Downbeat refuses to remove the only one or to give them another role. Service accounts do not count.\n\n" +
			"Downbeat limits invites: 20 may wait at a time, and it sends at most 20 invite emails a day for an account and 3 a day to one address.",
		Attributes: map[string]schema.Attribute{
			// No plan modifiers on the computed ones: a change of role can
			// make a new invite, and the person can accept at any time.
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The member's id (`mem_...`), or the invite's (`inv_...`) until the person accepts it.",
			},
			"email": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The person's address. Upper and lower case are the same. " +
					"Another address is another person: changing it removes this one, or cancels their invite, and invites the other, who must not be a member or invited yet.",
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$`), "must be a plain email address, e.g. sam@example.com")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(
					func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
						resp.RequiresReplace = !sameEmail(req.StateValue.ValueString(), req.PlanValue.ValueString())
					},
					"Another address replaces the member.", "Another address replaces the member.")},
			},
			"role": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "What they can do: `viewer`, `editor` or `admin`. A member's role changes at once. " +
					"An invite cannot change, so Terraform cancels it and sends a new one: the person gets another email, and the link in the older one stops working.",
				Validators: []validator.String{stringvalidator.OneOf(roles...)},
			},
			"status": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`invited` until the person accepts, then `active`. As of the last refresh.",
			},
			"expires_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When the invite stops working (RFC 3339); null for a member.",
			},
		},
	}
}

func (r *memberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

// sameEmail compares addresses as Downbeat does.
func sameEmail(a, b string) bool {
	return strings.ToLower(strings.TrimSpace(a)) == strings.ToLower(strings.TrimSpace(b))
}

// person is a member, or else the invite that waits for them.
type person struct {
	member *client.Member
	invite *client.Invite
}

// find looks an address up. Neither field is set when it has no access and no
// invite.
func (r *memberResource) find(ctx context.Context, email string) (person, error) {
	p, err := r.findMember(ctx, email)
	if err != nil || p.member != nil {
		return p, err
	}
	invites, err := r.client.ListInvites(ctx)
	if err != nil {
		return person{}, err
	}
	for _, i := range invites {
		if sameEmail(i.Email, email) {
			return person{invite: &i}, nil
		}
	}
	// They may have accepted between the two lists.
	return r.findMember(ctx, email)
}

func (r *memberResource) findMember(ctx context.Context, email string) (person, error) {
	members, err := r.client.ListMembers(ctx)
	if err != nil {
		return person{}, err
	}
	for _, m := range members {
		if sameEmail(m.Email, email) {
			return person{member: &m}, nil
		}
	}
	return person{}, nil
}

// invite invites an address. existing is the member or invite that is there
// already, and then nobody was invited.
func (r *memberResource) invite(ctx context.Context, email, role string) (made, existing person, err error) {
	i, err := r.client.CreateInvite(ctx, email, role)
	if err == nil {
		return person{invite: &i}, person{}, nil
	}
	// The API refuses both for a reason in words only, so look.
	var apiErr *client.Error
	if asAPIError(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity {
		if p, findErr := r.find(ctx, email); findErr == nil && p != (person{}) {
			return person{}, p, nil
		}
	}
	return person{}, person{}, err
}

// settleTries is how often Update and Delete start again because the person
// accepted, or someone changed their access, in the middle.
const settleTries = 5

var errUnsettled = errors.New("their access kept changing meanwhile; try again")

// setRole gives the address the role. An invite cannot change, so it is
// cancelled and sent anew. After an error, p is what is there, as far as is
// known, and gone says that the invite is gone and nothing took its place.
func (r *memberResource) setRole(ctx context.Context, email, role string) (p person, gone bool, err error) {
	cancelled := false
	defer func() {
		if err != nil && cancelled {
			err = fmt.Errorf("the invite with the old role is cancelled; run apply again to give them the new one: %w", err)
		}
	}()
	for range settleTries {
		p, err := r.find(ctx, email)
		if err != nil {
			return person{}, cancelled, err
		}
		switch {
		case p.member != nil && p.member.Role == role, p.invite != nil && p.invite.Role == role:
			return p, false, nil
		case p.member != nil:
			m, err := r.client.UpdateMember(ctx, p.member.ID, role)
			if err == nil {
				return person{member: &m}, false, nil
			}
			if !client.IsNotFound(err) {
				return p, false, err
			}
		case p.invite != nil:
			err := r.client.CancelInvite(ctx, p.invite.ID)
			if err != nil && !client.IsNotFound(err) {
				return p, false, err
			}
			cancelled = cancelled || err == nil
		default:
			made, existing, err := r.invite(ctx, email, role)
			if err != nil {
				return person{}, true, err
			}
			if existing == (person{}) {
				return made, false, nil
			}
			// Someone else was faster: look again.
		}
	}
	return person{}, cancelled, errUnsettled
}

func (p person) describe() string {
	if p.member != nil {
		return "is a member already, with the role " + p.member.Role
	}
	return "is invited already, with the role " + p.invite.Role
}

// fill sets everything but the address, which stays as it was written.
func (m *memberModel) fill(p person) {
	if p.member != nil {
		m.ID = types.StringValue(p.member.ID)
		m.Role = types.StringValue(p.member.Role)
		m.Status = types.StringValue("active")
		m.ExpiresAt = types.StringNull()
		return
	}
	m.ID = types.StringValue(p.invite.ID)
	m.Role = types.StringValue(p.invite.Role)
	m.Status = types.StringValue("invited")
	m.ExpiresAt = timeString(p.invite.ExpiresAt)
}

func (r *memberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	email := plan.Email.ValueString()
	existing, err := r.find(ctx, email)
	var made person
	if err == nil && existing == (person{}) {
		made, existing, err = r.invite(ctx, email, plan.Role.ValueString())
	}
	if err != nil {
		apiError(&resp.Diagnostics, "invite "+email, err)
		return
	}
	if existing != (person{}) {
		resp.Diagnostics.AddAttributeError(path.Root("email"), email+" "+existing.describe(),
			fmt.Sprintf("Nothing was changed. To manage their access here, import it first:\n\n"+
				"  terraform import downbeat_member.<name> %[1]s\n\n"+
				"or add an import block with id = %[1]q. The next plan shows what would change, such as their role.", email))
		return
	}
	plan.fill(made)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *memberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.find(ctx, state.Email.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "look up "+state.Email.ValueString(), err)
		return
	}
	if p == (person{}) {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fill(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *memberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, gone, err := r.setRole(ctx, plan.Email.ValueString(), plan.Role.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "change the role of "+plan.Email.ValueString(), err)
		switch {
		case gone:
			// Terraform ignores a removal by an update that fails, and keeps
			// the old state. So the state says that there is no invite, and
			// the next refresh removes the resource.
			state.ID, state.Status, state.ExpiresAt = types.StringNull(), types.StringNull(), types.StringNull()
		case p != (person{}):
			state.fill(p)
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	plan.fill(p)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *memberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	email := state.Email.ValueString()
	for range settleTries {
		p, err := r.find(ctx, email)
		if err != nil {
			apiError(&resp.Diagnostics, "look up "+email, err)
			return
		}
		what := "remove "
		switch {
		case p.member != nil:
			err = r.client.RemoveMember(ctx, p.member.ID)
		case p.invite != nil:
			what = "cancel the invite of "
			err = r.client.CancelInvite(ctx, p.invite.ID)
		default:
			return
		}
		if err == nil {
			return
		}
		if !client.IsNotFound(err) {
			apiError(&resp.Diagnostics, what+email, err)
			return
		}
		// Gone: cancelled or removed by someone else, or just accepted.
	}
	apiError(&resp.Diagnostics, "remove "+email, errUnsettled)
}

// ImportState takes the address.
func (r *memberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !strings.Contains(req.ID, "@") {
		resp.Diagnostics.AddError("Invalid import id", "Import a member by email address, e.g. sam@example.com.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), strings.TrimSpace(req.ID))...)
}
