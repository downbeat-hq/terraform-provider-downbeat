package provider

import (
	"context"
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
	_ resource.ResourceWithConfigure   = (*apiKeyResource)(nil)
	_ resource.ResourceWithImportState = (*apiKeyResource)(nil)
)

func newAPIKeyResource() resource.Resource { return &apiKeyResource{} }

type apiKeyResource struct{ client *client.Client }

type apiKeyModel struct {
	ID               types.String `tfsdk:"id"`
	ServiceAccountID types.String `tfsdk:"service_account_id"`
	Name             types.String `tfsdk:"name"`
	Role             types.String `tfsdk:"role"`
	Secret           types.String `tfsdk:"secret"`
	Prefix           types.String `tfsdk:"prefix"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

func (r *apiKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key"
}

func (r *apiKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "An API key of a service account. A key acts with the lower of its own role and its service account's. " +
			"Keys cannot be changed: any change makes a new key and revokes the old one. Destroying it revokes it. Needs an `admin` key.\n\n" +
			"The secret is stored in the Terraform state, so keep the state private and encrypted. " +
			"A key that is revoked outside Terraform is made again on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The key's id (`key_...`). Not secret.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"service_account_id": schema.StringAttribute{
				Required: true, MarkdownDescription: "The service account the key belongs to.",
				PlanModifiers: replace,
			},
			"name": schema.StringAttribute{
				Required: true, MarkdownDescription: "What the key is for, 1 to 100 characters.",
				Validators:    []validator.String{stringvalidator.LengthBetween(1, 100)},
				PlanModifiers: replace,
			},
			"role": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "`viewer`, `editor` or `admin`, no higher than the service account's role. Default: the service account's role.",
				Validators:          []validator.String{stringvalidator.OneOf(roles...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured(), stringplanmodifier.UseStateForUnknown()},
			},
			"secret": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "The key itself (`dbk_...`). Send it as `Authorization: Bearer <secret>`. Null for imported keys: Downbeat shows it only once.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"prefix": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The first characters of the secret, to tell keys apart.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When it was made (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *apiKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

func (m *apiKeyModel) fromAPI(k client.Key) {
	m.ID = types.StringValue(k.ID)
	m.Name = types.StringValue(k.Name)
	m.Role = types.StringValue(k.Role)
	m.Prefix = types.StringValue(k.Prefix)
	m.CreatedAt = timeString(k.CreatedAt)
}

func (r *apiKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan apiKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	k, err := r.client.CreateKey(ctx, plan.ServiceAccountID.ValueString(), plan.Name.ValueString(), plan.Role.ValueString())
	if err != nil {
		apiError(&resp.Diagnostics, "create API key", err)
		return
	}
	plan.fromAPI(k.Key)
	plan.Secret = types.StringValue(k.Secret)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *apiKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	sa, err := r.client.GetServiceAccount(ctx, state.ServiceAccountID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read service account", err)
		return
	}
	for _, k := range sa.Keys {
		if k.ID == state.ID.ValueString() {
			if k.RevokedAt != nil {
				break // revoked outside Terraform: gone
			}
			state.fromAPI(k)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *apiKeyResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	// Every configurable attribute requires replacement.
	resp.Diagnostics.AddError("API keys cannot be changed", "This is a bug in the provider: every change should replace the key.")
}

func (r *apiKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.RevokeKey(ctx, state.ServiceAccountID.ValueString(), state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "revoke API key", err)
	}
}

// ImportState takes "<service account id>/<key id>".
func (r *apiKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	sa, key, ok := strings.Cut(req.ID, "/")
	if !ok || sa == "" || key == "" {
		resp.Diagnostics.AddError("Invalid import id", "Import an API key as <service account id>/<key id>, e.g. sa_3f9c1a7e5b2d4c86/key_8e1b4d2c9a7f3e65.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service_account_id"), sa)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), key)...)
}
