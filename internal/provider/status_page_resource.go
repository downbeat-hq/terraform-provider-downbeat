package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*statusPageResource)(nil)
	_ resource.ResourceWithImportState = (*statusPageResource)(nil)
)

func newStatusPageResource() resource.Resource { return &statusPageResource{} }

type statusPageResource struct{ client *client.Client }

type statusPageModel struct {
	ID          types.String `tfsdk:"id"`
	Title       types.String `tfsdk:"title"`
	Slug        types.String `tfsdk:"slug"`
	Description types.String `tfsdk:"description"`
	Checks      types.List   `tfsdk:"checks"`
	URL         types.String `tfsdk:"url"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

type statusPageCheckModel struct {
	CheckID types.String `tfsdk:"check_id"`
	Label   types.String `tfsdk:"label"`
}

var statusPageCheckType = types.ObjectType{AttrTypes: map[string]attr.Type{"check_id": types.StringType, "label": types.StringType}}

func (r *statusPageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_status_page"
}

func (r *statusPageResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A status page: the state of the checks you choose, now and over the last 30 days. Needs an `editor` key.\n\n" +
			"The page is public as soon as it is made: anyone with its address can see it, without signing in. " +
			"It shows the title, the description, and each check's label, or the check's own name if it has no label.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The status page's id (`sp_...`).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Required: true, MarkdownDescription: "The page's heading, 1 to 100 characters.",
				Validators: []validator.String{stringvalidator.UTF8LengthBetween(1, 100), trimmed()},
			},
			"slug": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The last part of the page's address: 3 to 60 lower-case letters, digits and single hyphens, such as `acme-jobs`. " +
					"No two pages on Downbeat can have the same one. When it changes, the old address stops working at once.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(3, 60),
					stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`), "must be lower-case letters, digits and single hyphens, e.g. acme-jobs"),
				},
			},
			"description": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				MarkdownDescription: "A line under the heading, up to 500 characters. Default: none.",
				Validators:          []validator.String{stringvalidator.UTF8LengthAtMost(500), stringvalidator.Any(stringvalidator.OneOf(""), trimmed())},
			},
			"checks": schema.ListNestedAttribute{
				Optional: true, Computed: true,
				Default: listdefault.StaticValue(types.ListValueMust(statusPageCheckType, []attr.Value{})),
				MarkdownDescription: "The checks the page shows, in this order, at most 50. " +
					"Terraform owns the whole list: leaving it out means none, and a check added in the interface is removed on the next apply.",
				Validators: []validator.List{listvalidator.SizeAtMost(50)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"check_id": schema.StringAttribute{
						Required: true, MarkdownDescription: "The check's id, e.g. `downbeat_check.backup.id`. Each check can be listed once.",
					},
					"label": schema.StringAttribute{
						Optional: true, Computed: true, Default: stringdefault.StaticString(""),
						MarkdownDescription: "What the page calls the check, up to 100 characters. Default: the check's own name, which the public then sees.",
						Validators:          []validator.String{stringvalidator.UTF8LengthAtMost(100), stringvalidator.Any(stringvalidator.OneOf(""), trimmed())},
					},
				}},
			},
			"url": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The page's public address.",
				PlanModifiers: []planmodifier.String{keepWhileSame("slug")},
			},
			"created_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When the page was made (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// keepWhileSame plans the value in the state while the attribute it is made
// from does not change.
func keepWhileSame(source string) planmodifier.String { return sameSource{source} }

type sameSource struct{ attribute string }

func (s sameSource) Description(context.Context) string {
	return "Stays the same while " + s.attribute + " does."
}

func (s sameSource) MarkdownDescription(ctx context.Context) string { return s.Description(ctx) }

func (s sameSource) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}
	var was, will types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(s.attribute), &was)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(s.attribute), &will)...)
	if !resp.Diagnostics.HasError() && will.Equal(was) {
		resp.PlanValue = req.StateValue
	}
}

func (r *statusPageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

func (m *statusPageModel) fromAPI(ctx context.Context, p client.StatusPage, diags *diag.Diagnostics) {
	m.ID = types.StringValue(p.ID)
	m.Title = types.StringValue(p.Title)
	m.Slug = types.StringValue(p.Slug)
	m.Description = types.StringValue(p.Description)
	m.URL = types.StringValue(p.URL)
	m.CreatedAt = timeString(p.CreatedAt)
	checks := make([]statusPageCheckModel, len(p.Checks))
	for i, c := range p.Checks {
		checks[i] = statusPageCheckModel{CheckID: types.StringValue(c.CheckID), Label: types.StringValue(c.Label)}
	}
	list, d := types.ListValueFrom(ctx, statusPageCheckType, checks)
	diags.Append(d...)
	m.Checks = list
}

func (m statusPageModel) checks(ctx context.Context, diags *diag.Diagnostics) []client.StatusPageCheck {
	var checks []statusPageCheckModel
	diags.Append(m.Checks.ElementsAs(ctx, &checks, false)...)
	out := make([]client.StatusPageCheck, len(checks))
	for i, c := range checks {
		out[i] = client.StatusPageCheck{CheckID: c.CheckID.ValueString(), Label: c.Label.ValueString()}
	}
	return out
}

func (r *statusPageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan statusPageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	checks := plan.checks(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.CreateStatusPage(ctx, client.NewStatusPage{
		Slug: plan.Slug.ValueString(), Title: plan.Title.ValueString(), Description: plan.Description.ValueString(), Checks: checks,
	})
	if err != nil {
		apiError(&resp.Diagnostics, "create status page", err)
		return
	}
	plan.fromAPI(ctx, p, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *statusPageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state statusPageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	p, err := r.client.GetStatusPage(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read status page", err)
		return
	}
	state.fromAPI(ctx, p, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *statusPageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state statusPageModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var patch client.StatusPagePatch
	if !plan.Slug.Equal(state.Slug) {
		patch.Slug = plan.Slug.ValueStringPointer()
	}
	if !plan.Title.Equal(state.Title) {
		patch.Title = plan.Title.ValueStringPointer()
	}
	if !plan.Description.Equal(state.Description) {
		patch.Description = plan.Description.ValueStringPointer()
	}
	if !plan.Checks.Equal(state.Checks) {
		checks := plan.checks(ctx, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		patch.Checks = &checks
	}
	p, err := r.client.UpdateStatusPage(ctx, state.ID.ValueString(), patch)
	if err != nil {
		apiError(&resp.Diagnostics, "update status page", err)
		return
	}
	plan.fromAPI(ctx, p, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *statusPageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state statusPageModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteStatusPage(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete status page", err)
	}
}

func (r *statusPageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
