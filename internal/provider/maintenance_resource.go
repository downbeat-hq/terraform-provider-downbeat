package provider

import (
	"context"
	"net/http"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var (
	_ resource.ResourceWithConfigure      = (*windowResource)(nil)
	_ resource.ResourceWithImportState    = (*windowResource)(nil)
	_ resource.ResourceWithValidateConfig = (*windowResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*windowResource)(nil)
)

func newWindowResource() resource.Resource { return &windowResource{} }

type windowResource struct{ client *client.Client }

type windowModel struct {
	ID        types.String      `tfsdk:"id"`
	Name      types.String      `tfsdk:"name"`
	StartsAt  timetypes.RFC3339 `tfsdk:"starts_at"`
	EndsAt    timetypes.RFC3339 `tfsdk:"ends_at"`
	AllChecks types.Bool        `tfsdk:"all_checks"`
	CheckIDs  types.Set         `tfsdk:"check_ids"`
	State     types.String      `tfsdk:"state"`
	CreatedAt types.String      `tfsdk:"created_at"`
}

func (r *windowResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_maintenance_window"
}

func (r *windowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A maintenance window: while it is active, the checks it covers send no alerts. " +
			"A check that went down in the window and is still down when no window covers it any more alerts once then. Needs an `editor` key.\n\n" +
			"A window that has ended cannot change: if its settings change after it ended (for example it was ended early in the interface), Terraform replaces it with a new window. " +
			"Remove past windows from the configuration; destroying one deletes it from the history. " +
			"Destroying an active window ends it first, so alerts start again.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The window's id (`mw_...`).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required: true, MarkdownDescription: "What it is for, 1 to 200 characters.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 200)},
			},
			"starts_at": schema.StringAttribute{
				CustomType: timetypes.RFC3339Type{}, Required: true,
				MarkdownDescription: "When alerts stop, RFC 3339 (e.g. `2027-01-10T02:00:00Z` or `2027-01-10T06:00:00+04:00`). May be in the past, to cover what is going on now.",
			},
			"ends_at": schema.StringAttribute{
				CustomType: timetypes.RFC3339Type{}, Required: true,
				MarkdownDescription: "When alerts start again: in the future when the window is made, and at most 31 days after `starts_at`. " +
					"Setting it to now or earlier ends an active window.",
			},
			"all_checks": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Cover every check of the account, including checks made later.",
			},
			"check_ids": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				Default:             setdefault.StaticValue(emptySet(types.StringType)),
				MarkdownDescription: "The checks to cover, when `all_checks` is false, e.g. `[downbeat_check.backup.id]`.",
			},
			"state": schema.StringAttribute{
				Computed: true, MarkdownDescription: "`upcoming`, `active` or `ended`, as of the last refresh.",
			},
			"created_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When it was made (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *windowResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

// ModifyPlan replaces a window that has ended when its settings change:
// Downbeat cannot change an ended window, e.g. one ended early in the
// interface, so the configuration is met with a new window instead.
func (r *windowResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return // create or destroy
	}
	var state, plan windowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || state.State.ValueString() != "ended" {
		return
	}
	changed := map[string]bool{
		"name":       !plan.Name.Equal(state.Name),
		"all_checks": !plan.AllChecks.Equal(state.AllChecks),
		"check_ids":  !plan.CheckIDs.Equal(state.CheckIDs),
	}
	if eq, _ := state.StartsAt.StringSemanticEquals(ctx, plan.StartsAt); !eq {
		changed["starts_at"] = true
	}
	if eq, _ := state.EndsAt.StringSemanticEquals(ctx, plan.EndsAt); !eq {
		changed["ends_at"] = true
	}
	for _, attr := range []string{"name", "starts_at", "ends_at", "all_checks", "check_ids"} {
		if changed[attr] {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attr))
		}
	}
}

func (r *windowResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg windowModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.AllChecks.ValueBool() && !cfg.CheckIDs.IsNull() && !cfg.CheckIDs.IsUnknown() && len(cfg.CheckIDs.Elements()) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("check_ids"), "Invalid maintenance window",
			"Give all_checks = true or check_ids, not both.")
	}
	if cfg.StartsAt.IsNull() || cfg.StartsAt.IsUnknown() || cfg.EndsAt.IsNull() || cfg.EndsAt.IsUnknown() {
		return
	}
	start, d1 := cfg.StartsAt.ValueRFC3339Time()
	end, d2 := cfg.EndsAt.ValueRFC3339Time()
	if d1.HasError() || d2.HasError() {
		return // the type reports the bad value itself
	}
	if !end.After(start) {
		resp.Diagnostics.AddAttributeError(path.Root("ends_at"), "Invalid maintenance window", "ends_at must be after starts_at.")
	} else if end.Sub(start) > 31*24*time.Hour {
		resp.Diagnostics.AddAttributeError(path.Root("ends_at"), "Invalid maintenance window", "A window lasts at most 31 days.")
	}
}

func (m *windowModel) fromAPI(ctx context.Context, w client.Window, diags *diag.Diagnostics) {
	m.ID = types.StringValue(w.ID)
	m.Name = types.StringValue(w.Name)
	m.StartsAt = sameInstant(m.StartsAt, w.StartsAt)
	m.EndsAt = sameInstant(m.EndsAt, w.EndsAt)
	m.AllChecks = types.BoolValue(w.AllChecks)
	m.CheckIDs = stringSet(ctx, w.CheckIDs, diags)
	m.State = types.StringValue(w.State)
	m.CreatedAt = timeString(w.CreatedAt)
}

// sameInstant keeps the value as written in the configuration (any time
// zone) when it is the instant the API answered, else takes the API's.
func sameInstant(had timetypes.RFC3339, got time.Time) timetypes.RFC3339 {
	if !had.IsNull() && !had.IsUnknown() {
		if t, d := had.ValueRFC3339Time(); !d.HasError() && t.Equal(got) {
			return had
		}
	}
	return timetypes.NewRFC3339TimeValue(got.UTC())
}

func (m windowModel) times(diags *diag.Diagnostics) (start, end time.Time) {
	start, d := m.StartsAt.ValueRFC3339Time()
	diags.Append(d...)
	end, d = m.EndsAt.ValueRFC3339Time()
	diags.Append(d...)
	return start, end
}

func (m windowModel) checkIDs(ctx context.Context, diags *diag.Diagnostics) []string {
	ids := []string{}
	if !m.CheckIDs.IsNull() && !m.CheckIDs.IsUnknown() {
		diags.Append(m.CheckIDs.ElementsAs(ctx, &ids, false)...)
	}
	return ids
}

func (r *windowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan windowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	start, end := plan.times(&resp.Diagnostics)
	ids := plan.checkIDs(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.CreateWindow(ctx, client.NewWindow{
		Name: plan.Name.ValueString(), StartsAt: start, EndsAt: end,
		AllChecks: plan.AllChecks.ValueBool(), CheckIDs: ids,
	})
	if err != nil {
		apiError(&resp.Diagnostics, "create maintenance window", err)
		return
	}
	plan.fromAPI(ctx, w, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *windowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state windowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.GetWindow(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read maintenance window", err)
		return
	}
	state.fromAPI(ctx, w, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *windowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state windowModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	start, end := plan.times(&resp.Diagnostics)
	ids := plan.checkIDs(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	var patch client.WindowPatch
	if !plan.Name.Equal(state.Name) {
		patch.Name = plan.Name.ValueStringPointer()
	}
	if eq, _ := state.StartsAt.StringSemanticEquals(ctx, plan.StartsAt); !eq {
		patch.StartsAt = &start
	}
	if eq, _ := state.EndsAt.StringSemanticEquals(ctx, plan.EndsAt); !eq {
		patch.EndsAt = &end
	}
	if !plan.AllChecks.Equal(state.AllChecks) {
		patch.AllChecks = plan.AllChecks.ValueBoolPointer()
	}
	if !plan.CheckIDs.Equal(state.CheckIDs) {
		patch.CheckIDs = &ids
	}
	w, err := r.client.UpdateWindow(ctx, state.ID.ValueString(), patch)
	if err != nil {
		apiError(&resp.Diagnostics, "update maintenance window", err)
		return
	}
	plan.fromAPI(ctx, w, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *windowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state windowModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()
	w, err := r.client.GetWindow(ctx, id)
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read maintenance window", err)
		return
	}
	if w.State == "active" {
		if _, err := r.client.EndWindow(ctx, id); err != nil && !client.IsNotFound(err) {
			apiError(&resp.Diagnostics, "end maintenance window", err)
			return
		}
	}
	// An ended window can be deleted once the schedule engine has closed
	// it, within a few seconds; until then the API answers 422.
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := r.client.DeleteWindow(ctx, id)
		if err == nil || client.IsNotFound(err) {
			return
		}
		var apiErr *client.Error
		if !asAPIError(err, &apiErr) || apiErr.Status != http.StatusUnprocessableEntity || time.Now().After(deadline) {
			apiError(&resp.Diagnostics, "delete maintenance window", err)
			return
		}
		select {
		case <-ctx.Done():
			apiError(&resp.Diagnostics, "delete maintenance window", ctx.Err())
			return
		case <-time.After(time.Second):
		}
	}
}

func (r *windowResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
