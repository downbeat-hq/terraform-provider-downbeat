package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = (*checkResource)(nil)
	_ resource.ResourceWithImportState = (*checkResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*checkResource)(nil)
)

func newCheckResource() resource.Resource { return &checkResource{} }

type checkResource struct{ client *client.Client }

type checkModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Cron              types.String `tfsdk:"cron"`
	IntervalSeconds   types.Int64  `tfsdk:"interval_seconds"`
	TimeZone          types.String `tfsdk:"time_zone"`
	GraceSeconds      types.Int64  `tfsdk:"grace_seconds"`
	MaxRuntimeSeconds types.Int64  `tfsdk:"max_runtime_seconds"`
	HeartbeatSeconds  types.Int64  `tfsdk:"heartbeat_seconds"`
	Assertions        types.List   `tfsdk:"assertions"`
	AlertEmails       types.Set    `tfsdk:"alert_emails"`
	UnconfirmedEmails types.Set    `tfsdk:"unconfirmed_emails"`
	ChannelIDs        types.Set    `tfsdk:"channel_ids"`
	EmailAddress      types.String `tfsdk:"email_address"`
	EmailKeywords     types.Object `tfsdk:"email_keywords"`
	Paused            types.Bool   `tfsdk:"paused"`
	Status            types.String `tfsdk:"status"`
	PingURL           types.String `tfsdk:"ping_url"`
	CreatedAt         types.String `tfsdk:"created_at"`
}

func (r *checkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_check"
}

func (r *checkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A check watches one scheduled job. It expects pings on a cron schedule or at an interval, " +
			"and goes down (and alerts) when a ping is late, missing or reports failure. Needs an `editor` key.\n\n" +
			"A check is watched as soon as it is made: if no run is reported by the first expected time plus the grace period, it goes down and alerts. " +
			"Create it when the job is ready to run, or set `paused` until then.\n\n" +
			"Checks that the Kubernetes agent makes follow their CronJobs; manage those with the agent's annotations, not here.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true, MarkdownDescription: "The check's id.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required: true, MarkdownDescription: "What the job is, 1 to 200 characters.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 200)},
			},
			"cron": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Cron expression: five fields, or a macro such as `@daily`, in `time_zone`. " +
					"Exactly one of `cron` and `interval_seconds` must be set.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
					stringvalidator.ExactlyOneOf(path.MatchRoot("cron"), path.MatchRoot("interval_seconds")),
				},
			},
			"interval_seconds": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Expected seconds between pings, for jobs that run at a fixed interval.",
				Validators:          []validator.Int64{int64validator.AtLeast(1)},
			},
			"time_zone": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("UTC"),
				MarkdownDescription: "IANA time zone the cron expression runs in, e.g. `Europe/Berlin`. Default `UTC`.",
			},
			"grace_seconds": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(300),
				MarkdownDescription: "How long after the expected time a ping may still arrive before the check goes down. Default 300.",
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
			},
			"max_runtime_seconds": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				MarkdownDescription: "Longest a run may take after its start ping before the check goes down. 0 (the default) for no limit.",
				Validators:          []validator.Int64{int64validator.AtLeast(0)},
			},
			"heartbeat_seconds": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(0),
				MarkdownDescription: "For long jobs and AI agents: the longest a run may go without a ping (log pings count) before the check goes down as stalled, 30 to 86400. 0 (the default) for off.",
				Validators:          []validator.Int64{int64validator.Any(int64validator.OneOf(0), int64validator.Between(30, 86400))},
			},
			"assertions": schema.ListNestedAttribute{
				Optional: true, Computed: true,
				Default:             listdefault.StaticValue(types.ListValueMust(types.ObjectType{AttrTypes: assertionAttrTypes}, []attr.Value{})),
				MarkdownDescription: "Rules on values the job reports with its success pings (`metric=rows:1200`), at most 10. A success that breaks one counts as a failure.",
				Validators:          []validator.List{listvalidator.SizeAtMost(10)},
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"metric": schema.StringAttribute{
						Required: true,
						MarkdownDescription: "The value's name as the job reports it (lower-case letter, then lower-case letters, digits or `_`, at most 40), " +
							"or `duration`: the run time in seconds from the start ping.",
						Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`),
							"must be a lower-case letter, then lower-case letters, digits or _ (at most 40 characters)")},
					},
					"op": schema.StringAttribute{
						Required: true, MarkdownDescription: "How the reported value must compare with `value`: `<`, `<=`, `>`, `>=`, `==` or `!=`.",
						Validators: []validator.String{stringvalidator.OneOf("<", "<=", ">", ">=", "==", "!=")},
					},
					"value": schema.Float64Attribute{
						Required: true, MarkdownDescription: "The number to compare with; seconds for `duration`.",
					},
				}},
			},
			"alert_emails": schema.SetAttribute{
				ElementType: types.StringType, Optional: true, Computed: true,
				Default: setdefault.StaticValue(emptySet(types.StringType)),
				MarkdownDescription: "Email addresses that get alerts. Give plain addresses (`ops@example.com`). Leaving it out means none. " +
					"An address gets alerts once someone has confirmed it, see `unconfirmed_emails`.",
			},
			"unconfirmed_emails": schema.SetAttribute{
				ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Those of `alert_emails` that get no alerts yet, because nobody has confirmed them.",
			},
			"channel_ids": schema.SetAttribute{
				ElementType: types.Int64Type, Optional: true, Computed: true,
				Default: setdefault.StaticValue(emptySet(types.Int64Type)),
				MarkdownDescription: "Ids of the Slack, Telegram, ntfy, Pushover and webhook channels that get alerts, e.g. `downbeat_channel.slack.id`. " +
					"Terraform owns the whole list: leaving it out means no channels, so a channel ticked in the interface is removed on the next apply.",
			},
			"email_address": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Where the check takes pings by email: each email to it is a ping. Anyone with it can ping, so it is sensitive. " +
					"Null while Downbeat has ping by email switched off.",
				// Not UseStateForUnknown: null in the state does not mean that
				// the check has none now.
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseNonNullStateForUnknown()},
			},
			"email_keywords": schema.SingleNestedAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Words that sort the emails to `email_address` by their subject; upper and lower case are the same. " +
					"With no keywords at all, every email is a success. " +
					"Left out, a new check gets none and an existing one keeps what it has, also what was set in the interface. " +
					"Once given, Terraform owns all three lists: one that is left out is empty, and `{}` removes every keyword.",
				PlanModifiers: []planmodifier.Object{objectplanmodifier.UseNonNullStateForUnknown()},
				Attributes: map[string]schema.Attribute{
					"success": keywordsAttribute("A subject with one of these is a success."),
					"fail":    keywordsAttribute("A subject with one of these is a failure. Checked first."),
					"start":   keywordsAttribute("A subject with one of these starts a run."),
				},
			},
			"paused": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "A paused check expects no pings and sends no alerts. Pings are still stored. " +
					"Pausing a check that is down ends the outage, without an alert. Setting it back to `false` resumes the check; " +
					"Downbeat refuses that while the check's Kubernetes CronJob is suspended or the plan has no room for the check.",
			},
			"status": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "As of the last refresh: `new` (waiting for a run that is not overdue: none was reported yet, or the check was resumed after its last run failed or was missed), " +
					"`up`, `running`, `down` (until a run succeeds) or `paused`. New values can be added.",
			},
			"ping_url": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "Where the job pings, e.g. `curl -fsS -m 10 --retry 7 --retry-all-errors $PING_URL`, which keeps trying for about two minutes. " +
					"curl before 7.71 does not know `--retry-all-errors`: leave it out there. Anyone with the address can ping, so it is sensitive.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed: true, MarkdownDescription: "When the check was made (RFC 3339).",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func keywordsAttribute(desc string) schema.SetAttribute {
	return schema.SetAttribute{
		// Computed only so that Terraform keeps the keywords in the state when
		// the configuration leaves email_keywords out altogether.
		ElementType: types.StringType, Optional: true, Computed: true,
		MarkdownDescription: desc + " At most 10.",
		PlanModifiers:       []planmodifier.Set{leftOutIsNone{}},
		Validators: []validator.Set{
			setvalidator.SizeAtMost(10),
			setvalidator.ValueStringsAre(trimmed()),
		},
	}
}

// leftOutIsNone plans no keywords for a list that is left out of
// email_keywords, rather than those the check has.
type leftOutIsNone struct{}

func (leftOutIsNone) Description(context.Context) string {
	return "Left out of email_keywords, the list is empty."
}

func (m leftOutIsNone) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (leftOutIsNone) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	var keywords types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, req.Path.ParentPath(), &keywords)...)
	if !resp.Diagnostics.HasError() && !keywords.IsNull() && req.ConfigValue.IsNull() {
		resp.PlanValue = types.SetNull(types.StringType)
	}
}

// ModifyPlan makes what Downbeat works out unknown when the check changes. The
// framework does that too, but before leftOutIsNone finds its change.
func (r *checkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringUnknown())...)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("unconfirmed_emails"), types.SetUnknown(types.StringType))...)
	// Downbeat may have switched ping by email on since.
	var address types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("email_address"), &address)...)
	if address.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("email_address"), types.StringUnknown())...)
	}
}

func (r *checkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = resourceClient(req, resp)
}

// fromAPI fills m from the API's check.
func (m *checkModel) fromAPI(ctx context.Context, c client.Check, diags *diag.Diagnostics) {
	m.ID = types.StringValue(c.ID)
	m.Name = types.StringValue(c.Name)
	m.Cron, m.IntervalSeconds = types.StringNull(), types.Int64Null()
	if c.Cron != "" {
		m.Cron = types.StringValue(c.Cron)
	}
	if c.IntervalSeconds != 0 {
		m.IntervalSeconds = types.Int64Value(c.IntervalSeconds)
	}
	m.TimeZone = types.StringValue(c.TimeZone)
	m.GraceSeconds = types.Int64Value(c.GraceSeconds)
	m.MaxRuntimeSeconds = types.Int64Value(c.MaxRuntimeSeconds)
	m.HeartbeatSeconds = types.Int64Value(c.HeartbeatSeconds)
	m.Assertions = assertionList(c.Assertions, diags)
	m.AlertEmails = stringSet(ctx, c.AlertEmails, diags)
	m.UnconfirmedEmails = stringSet(ctx, c.UnconfirmedEmails, diags)
	m.ChannelIDs = int64Set(ctx, c.ChannelIDs, diags)
	m.EmailAddress = types.StringNull()
	if c.EmailAddress != "" {
		m.EmailAddress = types.StringValue(c.EmailAddress)
	}
	m.EmailKeywords = keywordsObject(ctx, m.EmailKeywords, c.EmailKeywords, diags)
	m.Paused = types.BoolValue(c.Status == "paused")
	m.Status = types.StringValue(c.Status)
	m.PingURL = types.StringValue(c.PingURL)
	m.CreatedAt = timeString(c.CreatedAt)
}

var assertionAttrTypes = map[string]attr.Type{"metric": types.StringType, "op": types.StringType, "value": types.Float64Type}

type assertionModel struct {
	Metric types.String  `tfsdk:"metric"`
	Op     types.String  `tfsdk:"op"`
	Value  types.Float64 `tfsdk:"value"`
}

func assertionList(as []client.Assertion, diags *diag.Diagnostics) types.List {
	elems := make([]attr.Value, len(as))
	for i, a := range as {
		obj, d := types.ObjectValue(assertionAttrTypes, map[string]attr.Value{
			"metric": types.StringValue(a.Metric), "op": types.StringValue(a.Op), "value": types.Float64Value(a.Value),
		})
		diags.Append(d...)
		elems[i] = obj
	}
	l, d := types.ListValue(types.ObjectType{AttrTypes: assertionAttrTypes}, elems)
	diags.Append(d...)
	return l
}

func (m checkModel) assertions(ctx context.Context, diags *diag.Diagnostics) []client.Assertion {
	out := []client.Assertion{}
	if m.Assertions.IsNull() || m.Assertions.IsUnknown() {
		return out
	}
	var as []assertionModel
	diags.Append(m.Assertions.ElementsAs(ctx, &as, false)...)
	for _, a := range as {
		out = append(out, client.Assertion{Metric: a.Metric.ValueString(), Op: a.Op.ValueString(), Value: a.Value.ValueFloat64()})
	}
	return out
}

var keywordsAttrTypes = map[string]attr.Type{
	"success": types.SetType{ElemType: types.StringType},
	"fail":    types.SetType{ElemType: types.StringType},
	"start":   types.SetType{ElemType: types.StringType},
}

// keywordsObject is the API's keywords for the state. The API answers an
// empty list whether a configuration says [] or leaves the list out, so an
// empty one stays what it was in had: [] or null.
func keywordsObject(ctx context.Context, had types.Object, k client.EmailKeywords, diags *diag.Diagnostics) types.Object {
	vals := map[string]attr.Value{}
	for name, words := range map[string][]string{"success": k.Success, "fail": k.Fail, "start": k.Start} {
		vals[name] = types.SetNull(types.StringType)
		if old, ok := had.Attributes()[name]; len(words) > 0 || ok && !old.IsNull() {
			vals[name] = stringSet(ctx, words, diags)
		}
	}
	obj, d := types.ObjectValue(keywordsAttrTypes, vals)
	diags.Append(d...)
	return obj
}

// emailKeywords is what to send, or nil to leave the keywords alone.
func (m checkModel) emailKeywords(ctx context.Context, diags *diag.Diagnostics) *client.EmailKeywords {
	if m.EmailKeywords.IsNull() || m.EmailKeywords.IsUnknown() {
		return nil
	}
	list := func(name string) []string {
		out := []string{}
		if s, ok := m.EmailKeywords.Attributes()[name].(types.Set); ok && !s.IsNull() {
			diags.Append(s.ElementsAs(ctx, &out, false)...)
		}
		return out
	}
	return &client.EmailKeywords{Success: list("success"), Fail: list("fail"), Start: list("start")}
}

func (m checkModel) lists(ctx context.Context, diags *diag.Diagnostics) (emails []string, channels []int64) {
	emails, channels = []string{}, []int64{}
	if !m.AlertEmails.IsNull() && !m.AlertEmails.IsUnknown() {
		diags.Append(m.AlertEmails.ElementsAs(ctx, &emails, false)...)
	}
	if !m.ChannelIDs.IsNull() && !m.ChannelIDs.IsUnknown() {
		diags.Append(m.ChannelIDs.ElementsAs(ctx, &channels, false)...)
	}
	return emails, channels
}

func (r *checkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan checkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	emails, channels := plan.lists(ctx, &resp.Diagnostics)
	keywords := plan.emailKeywords(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	grace := plan.GraceSeconds.ValueInt64()
	in := client.NewCheck{
		Name:              plan.Name.ValueString(),
		Cron:              plan.Cron.ValueString(),
		IntervalSeconds:   plan.IntervalSeconds.ValueInt64(),
		TimeZone:          plan.TimeZone.ValueString(),
		GraceSeconds:      &grace,
		MaxRuntimeSeconds: plan.MaxRuntimeSeconds.ValueInt64(),
		HeartbeatSeconds:  plan.HeartbeatSeconds.ValueInt64(),
		Assertions:        plan.assertions(ctx, &resp.Diagnostics),
		AlertEmails:       emails,
		ChannelIDs:        channels,
		EmailKeywords:     keywords,
	}
	c, err := r.client.CreateCheck(ctx, in)
	if err != nil {
		apiError(&resp.Diagnostics, "create check", err)
		return
	}
	// Save the id at once, so a failure below leaves a check Terraform
	// knows about rather than an orphan.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), c.ID)...)
	if plan.Paused.ValueBool() {
		if c, err = r.client.SetPaused(ctx, c.ID, true); err != nil {
			apiError(&resp.Diagnostics, "pause check", err)
			return
		}
	}
	plan.fromAPI(ctx, c, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *checkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state checkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, err := r.client.GetCheck(ctx, state.ID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		apiError(&resp.Diagnostics, "read check", err)
		return
	}
	state.fromAPI(ctx, c, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *checkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state checkModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	// Send only what changed: a schedule change works the deadline out
	// again, so it is not sent when the schedule stays the same.
	var patch client.CheckPatch
	changed := false
	if !plan.Name.Equal(state.Name) {
		patch.Name, changed = plan.Name.ValueStringPointer(), true
	}
	if !plan.Cron.Equal(state.Cron) || !plan.IntervalSeconds.Equal(state.IntervalSeconds) {
		if !plan.Cron.IsNull() {
			patch.Cron = plan.Cron.ValueStringPointer()
		} else {
			patch.IntervalSeconds = plan.IntervalSeconds.ValueInt64Pointer()
		}
		changed = true
	}
	if !plan.TimeZone.Equal(state.TimeZone) {
		patch.TimeZone, changed = plan.TimeZone.ValueStringPointer(), true
	}
	if !plan.GraceSeconds.Equal(state.GraceSeconds) {
		patch.GraceSeconds, changed = plan.GraceSeconds.ValueInt64Pointer(), true
	}
	if !plan.MaxRuntimeSeconds.Equal(state.MaxRuntimeSeconds) {
		patch.MaxRuntimeSeconds, changed = plan.MaxRuntimeSeconds.ValueInt64Pointer(), true
	}
	if !plan.HeartbeatSeconds.Equal(state.HeartbeatSeconds) {
		patch.HeartbeatSeconds, changed = plan.HeartbeatSeconds.ValueInt64Pointer(), true
	}
	if !plan.Assertions.Equal(state.Assertions) {
		as := plan.assertions(ctx, &resp.Diagnostics)
		patch.Assertions, changed = &as, true
	}
	emails, channels := plan.lists(ctx, &resp.Diagnostics)
	keywords := plan.emailKeywords(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if keywords != nil && !plan.EmailKeywords.Equal(state.EmailKeywords) {
		patch.EmailKeywords, changed = keywords, true
	}
	if !plan.AlertEmails.Equal(state.AlertEmails) {
		patch.AlertEmails, changed = &emails, true
	}
	if !plan.ChannelIDs.Equal(state.ChannelIDs) {
		patch.ChannelIDs, changed = &channels, true
	}

	var (
		c   client.Check
		err error
	)
	if changed {
		if c, err = r.client.UpdateCheck(ctx, id, patch); err != nil {
			apiError(&resp.Diagnostics, "update check", err)
			return
		}
	}
	if !plan.Paused.Equal(state.Paused) {
		if c, err = r.client.SetPaused(ctx, id, plan.Paused.ValueBool()); err != nil {
			apiError(&resp.Diagnostics, "pause or resume check", err)
			return
		}
	}
	if c.ID == "" {
		if c, err = r.client.GetCheck(ctx, id); err != nil {
			apiError(&resp.Diagnostics, "read check", err)
			return
		}
	}
	plan.fromAPI(ctx, c, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *checkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state checkModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteCheck(ctx, state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		apiError(&resp.Diagnostics, "delete check", err)
	}
}

func (r *checkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
