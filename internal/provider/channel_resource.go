package provider

import (
	"context"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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
	_ resource.ResourceWithConfigure   = (*channelResource)(nil)
	_ resource.ResourceWithImportState = (*channelResource)(nil)
)

func newChannelResource() resource.Resource { return &channelResource{} }

type channelResource struct{ client *client.Client }

type channelModel struct {
	ID            types.String `tfsdk:"id"`
	Kind          types.String `tfsdk:"kind"`
	URL           types.String `tfsdk:"url"`
	Name          types.String `tfsdk:"name"`
	Target        types.String `tfsdk:"target"`
	SigningSecret types.String `tfsdk:"signing_secret"`
	CreatedAt     types.String `tfsdk:"created_at"`
}

func (r *channelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_channel"
}

// replaceIfKnown replaces the channel when the url changes, except after
// an import: the API never shows a channel's full address again, so an
// imported channel has no url in state, and setting it is not a change.
func replaceIfKnown(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = !req.StateValue.IsNull()
}

func (r *channelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Slack or webhook alert channel. Checks alert it when they list its id in `channel_ids`. Needs an `editor` key.\n\n" +
			"Telegram chats are connected in the Downbeat interface, through the Downbeat bot; read them with the `downbeat_channel` data source.\n\n" +
			"Webhooks get a JSON POST signed with `Downbeat-Signature: t=<unix time>,v1=<hex HMAC-SHA256 of \"<t>.<body>\">` using `signing_secret`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The channel's id, for a check's `channel_ids`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"kind": schema.StringAttribute{
				Required: true, MarkdownDescription: "`slack` or `webhook`. Changing it replaces the channel.",
				Validators:    []validator.String{stringvalidator.OneOf("slack", "webhook")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"url": schema.StringAttribute{
				Required: true, Sensitive: true,
				MarkdownDescription: "For `slack`, the incoming-webhook address (`https://hooks.slack.com/services/...`). " +
					"For `webhook`, a public `https://` address. Downbeat never shows it again, so changes made outside Terraform are not detected. " +
					"Changing it replaces the channel (and, for webhooks, its signing secret).",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIf(replaceIfKnown,
					"Changing the address replaces the channel.", "Changing the address replaces the channel.")},
			},
			"name": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "What the interface calls it, 1 to 100 characters. Default: the kind (`Slack`, `Webhook`).",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"target": schema.StringAttribute{
				Computed: true, MarkdownDescription: "Where it goes, shortened so that no secret part shows, e.g. `example.com/…`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"signing_secret": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Webhook signing secret (`whsec_...`), to check the `Downbeat-Signature` header. " +
					"Downbeat shows it only when the channel is made, so it is null for imported channels and for Slack.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When the channel was added (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *channelResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

func (m *channelModel) fromAPI(c client.Channel) {
	m.ID = types.StringValue(strconv.FormatInt(c.ID, 10))
	m.Kind = types.StringValue(c.Kind)
	m.Name = types.StringValue(c.Name)
	m.Target = types.StringValue(c.Target)
	m.CreatedAt = timeString(c.CreatedAt)
	if c.SigningSecret != "" {
		m.SigningSecret = types.StringValue(c.SigningSecret)
	} else if m.SigningSecret.IsUnknown() {
		m.SigningSecret = types.StringNull()
	}
}

func parseChannelID(s string, diags *diag.Diagnostics) (int64, bool) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		diags.AddError("Invalid channel id", "A channel id is a number, got "+strconv.Quote(s)+".")
		return 0, false
	}
	return id, true
}

func (r *channelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan channelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.client.CreateChannel(ctx, client.NewChannel{
		Kind: plan.Kind.ValueString(),
		URL:  plan.URL.ValueString(),
		Name: plan.Name.ValueString(), // empty when unknown: the API picks the default
	})
	if err != nil {
		apiError(&resp.Diagnostics, "create channel", err)
		return
	}
	plan.fromAPI(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *channelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state channelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, ok := parseChannelID(state.ID.ValueString(), &resp.Diagnostics)
	if !ok {
		return
	}
	c, err := r.client.GetChannel(ctx, id)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read channel", err)
		return
	}
	state.fromAPI(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *channelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state channelModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, ok := parseChannelID(state.ID.ValueString(), &resp.Diagnostics)
	if !ok {
		return
	}
	var (
		c   client.Channel
		err error
	)
	if !plan.Name.IsUnknown() && !plan.Name.Equal(state.Name) {
		c, err = r.client.RenameChannel(ctx, id, plan.Name.ValueString())
	} else {
		c, err = r.client.GetChannel(ctx, id)
	}
	if err != nil {
		apiError(&resp.Diagnostics, "update channel", err)
		return
	}
	// The url only changes in place after an import (see replaceIfKnown);
	// it is kept from the plan.
	plan.SigningSecret = state.SigningSecret
	plan.fromAPI(c)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *channelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state channelModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id, ok := parseChannelID(state.ID.ValueString(), &resp.Diagnostics)
	if !ok {
		return
	}
	if err := r.client.DeleteChannel(ctx, id); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete channel", err)
	}
}

func (r *channelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
