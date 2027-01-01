package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.ResourceWithConfigure   = (*alertEmailResource)(nil)
	_ resource.ResourceWithImportState = (*alertEmailResource)(nil)
)

func newAlertEmailResource() resource.Resource { return &alertEmailResource{} }

// alertEmailResource is the one setting of an address that checks alert. The
// API makes and removes addresses by itself: it lists one while a check alerts
// it or its run details are on. So an address that is not listed has them off,
// and only switching them on needs it to be there. Were "off" to need it too,
// every apply would fail once the last check dropped the address.
//
// The API keeps addresses as the checks write them, so two that differ only in
// upper and lower case are two, each with its own id and setting.
type alertEmailResource struct{ client *client.Client }

type alertEmailModel struct {
	ID                types.Int64  `tfsdk:"id"`
	Email             types.String `tfsdk:"email"`
	IncludeRunDetails types.Bool   `tfsdk:"include_run_details"`
	Confirmed         types.Bool   `tfsdk:"confirmed"`
	Checks            types.Int64  `tfsdk:"checks"`
}

func (r *alertEmailResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_alert_email"
}

func (r *alertEmailResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The settings of an email address that checks alert. Needs an `editor` key.\n\n" +
			"This does not add the address: list it in the `alert_emails` of a `downbeat_check`. " +
			"To switch the run details on, a check has to alert the address first, so take `email` from the check, as in the example, or use `depends_on`.\n\n" +
			"The setting belongs to the address, not to a check, so use one resource for each address, however many checks alert it. " +
			"With two resources for one address, destroying one switches the run details off for the other too, until the next apply. " +
			"Upper and lower case count: `Ops@example.com` and `ops@example.com` are two addresses here.\n\n" +
			"Creating it changes an address that is there already, also one that was set in the interface. " +
			"Destroying it switches the run details off; the checks go on alerting the address.",
		Attributes: map[string]schema.Attribute{
			// No plan modifiers on the computed ones: switching the run
			// details off can make the address go, and its id with it.
			"id": schema.Int64Attribute{
				Computed: true, MarkdownDescription: "The address's id. Null when no check alerts the address and its run details are off. It is not a channel id.",
			},
			"email": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The address, spelled as in the check's `alert_emails`, upper and lower case included. " +
					"Changing it to another address switches the run details of this one off, and sets those of the other.",
				Validators:    []validator.String{plainEmail()},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"include_run_details": schema.BoolAttribute{
				Required: true,
				MarkdownDescription: "Whether alerts to this address also carry the link to the run and the end of its output (at most 10 lines and 1,000 characters). " +
					"Whoever reads the alerts sees that text.",
			},
			"confirmed": schema.BoolAttribute{
				Computed: true, MarkdownDescription: "Whether someone has confirmed the address. It gets no alerts before that. Null when no check alerts the address and its run details are off.",
			},
			"checks": schema.Int64Attribute{
				Computed: true, MarkdownDescription: "How many checks alert the address. As of the last refresh.",
			},
		},
	}
}

func (r *alertEmailResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

// find returns nil when the address is not listed.
func (r *alertEmailResource) find(ctx context.Context, email string) (*client.AlertEmail, error) {
	list, err := r.client.ListAlertEmails(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if a.Email == email {
			return &a, nil
		}
	}
	return nil, nil
}

// set switches the run details of an address, and returns it as it then is, or
// nil when it is not listed.
func (r *alertEmailResource) set(ctx context.Context, email string, on bool) (*client.AlertEmail, error) {
	a, err := r.find(ctx, email)
	if err != nil || a == nil || a.IncludeRunDetails == on {
		return a, err
	}
	changed, err := r.client.UpdateAlertEmail(ctx, a.ID, on)
	if client.IsNotFound(err) {
		return nil, nil // the last check dropped it just now
	}
	if err != nil {
		return nil, err
	}
	if !on && changed.Checks == 0 {
		return nil, nil // only the run details kept it
	}
	return &changed, nil
}

// fill sets everything but the address.
func (m *alertEmailModel) fill(a *client.AlertEmail) {
	if a == nil {
		m.ID, m.Confirmed = types.Int64Null(), types.BoolNull()
		m.IncludeRunDetails, m.Checks = types.BoolValue(false), types.Int64Value(0)
		return
	}
	m.ID, m.Confirmed = types.Int64Value(a.ID), types.BoolValue(a.Confirmed)
	m.IncludeRunDetails, m.Checks = types.BoolValue(a.IncludeRunDetails), types.Int64Value(int64(a.Checks))
}

// otherCase says which listed addresses differ from this one only in upper and
// lower case. It is for an error, so it passes over one of its own.
func (r *alertEmailResource) otherCase(ctx context.Context, email string) string {
	list, _ := r.client.ListAlertEmails(ctx)
	var found []string
	for _, a := range list {
		if strings.EqualFold(a.Email, email) {
			found = append(found, a.Email)
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "Downbeat has " + strings.Join(found, " and ") + ". Upper and lower case have to match: spell the address as the check does. "
}

// apply is Create and Update. It returns false after an error.
func (r *alertEmailResource) apply(ctx context.Context, plan *alertEmailModel, diags *diag.Diagnostics) bool {
	email, on := plan.Email.ValueString(), plan.IncludeRunDetails.ValueBool()
	a, err := r.set(ctx, email, on)
	if err != nil {
		apiError(diags, "change the alert email address "+email, err)
		return false
	}
	if a == nil && on {
		diags.AddAttributeError(path.Root("email"), "No check alerts "+email,
			"Nothing was changed. "+r.otherCase(ctx, email)+"A check has to alert the address before its run details can be switched on: add it to the check's alert_emails. "+
				"If a check in this configuration does that, let this resource wait for it, with\n\n"+
				"  email = one(downbeat_check.<name>.alert_emails)\n\n"+
				"when that is the check's only address, or else with\n\n"+
				"  depends_on = [downbeat_check.<name>]")
		return false
	}
	plan.fill(a)
	return true
}

func (r *alertEmailResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan alertEmailModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *alertEmailResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alertEmailModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	a, err := r.find(ctx, state.Email.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "look up the alert email address "+state.Email.ValueString(), err)
		return
	}
	// Gone is as good as off. It is not what "on" wants, nor an import, where
	// the setting is null yet.
	if a == nil && (state.IncludeRunDetails.IsNull() || state.IncludeRunDetails.ValueBool()) {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fill(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *alertEmailResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan alertEmailModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !r.apply(ctx, &plan, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *alertEmailResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alertEmailModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := r.set(ctx, state.Email.ValueString(), false); err != nil {
		apiError(&resp.Diagnostics, "switch off the run details of "+state.Email.ValueString(), err)
	}
}

// ImportState takes the address.
func (r *alertEmailResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !strings.Contains(req.ID, "@") {
		resp.Diagnostics.AddError("Invalid import id", "Import an alert email address by the address itself, e.g. ops@example.com.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), strings.TrimSpace(req.ID))...)
}
