package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

// ---- downbeat_check ----

func newCheckDataSource() datasource.DataSource { return &checkDataSource{} }

type checkDataSource struct{ client *client.Client }

type checkDataModel struct {
	checkModel
	LastPingAt   types.String `tfsdk:"last_ping_at"`
	RunStartedAt types.String `tfsdk:"run_started_at"`
	NextDeadline types.String `tfsdk:"next_deadline"`
	Kubernetes   types.Object `tfsdk:"kubernetes"`
}

var kubernetesAttrTypes = map[string]attrType{
	"cluster_id": types.StringType, "cluster": types.StringType,
	"namespace": types.StringType, "name": types.StringType,
}

func (d *checkDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_check"
}

func (d *checkDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	lookup := []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))}
	computed := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a check by id or by name, for example one the Kubernetes agent made, to use its ping URL or settings elsewhere.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "The check's id. Give `id` or `name`.", Validators: lookup},
			"name": schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "The check's name. It must match exactly one check."},
			"cron": computed("Cron expression, for cron checks."),
			"interval_seconds": schema.Int64Attribute{
				Computed: true, MarkdownDescription: "Expected seconds between pings, for interval checks.",
			},
			"time_zone":           computed("IANA time zone of the cron expression."),
			"grace_seconds":       schema.Int64Attribute{Computed: true, MarkdownDescription: "Grace period in seconds."},
			"max_runtime_seconds": schema.Int64Attribute{Computed: true, MarkdownDescription: "Longest a run may take; 0 for no limit."},
			"heartbeat_seconds":   schema.Int64Attribute{Computed: true, MarkdownDescription: "Longest a run may go without a ping; 0 for off."},
			"assertions": schema.ListNestedAttribute{
				Computed: true, MarkdownDescription: "Rules on values the job reports with its success pings.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"metric": computed("The value's name, or `duration`."),
					"op":     computed("`<`, `<=`, `>`, `>=`, `==` or `!=`."),
					"value":  schema.Float64Attribute{Computed: true, MarkdownDescription: "The number to compare with."},
				}},
			},
			"alert_emails": schema.SetAttribute{ElementType: types.StringType, Computed: true, MarkdownDescription: "Addresses that get alerts."},
			"unconfirmed_emails": schema.SetAttribute{ElementType: types.StringType, Computed: true,
				MarkdownDescription: "Those of `alert_emails` that get no alerts yet, because nobody has confirmed them."},
			"channel_ids": schema.SetAttribute{ElementType: types.Int64Type, Computed: true, MarkdownDescription: "Channels that get alerts."},
			"email_address": schema.StringAttribute{Computed: true, Sensitive: true,
				MarkdownDescription: "Where the check takes pings by email. Null while Downbeat has ping by email switched off."},
			"email_keywords": schema.SingleNestedAttribute{
				Computed: true, MarkdownDescription: "Words that sort the emails to `email_address` by their subject. With none, every email is a success.",
				Attributes: map[string]schema.Attribute{
					"success": schema.SetAttribute{ElementType: types.StringType, Computed: true, MarkdownDescription: "A subject with one of these is a success."},
					"fail":    schema.SetAttribute{ElementType: types.StringType, Computed: true, MarkdownDescription: "A subject with one of these is a failure. Checked first."},
					"start":   schema.SetAttribute{ElementType: types.StringType, Computed: true, MarkdownDescription: "A subject with one of these starts a run."},
				},
			},
			"paused":       schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the check is paused."},
			"status":       computed("`new`, `up`, `running`, `down` or `paused`. New values can be added."),
			"ping_url":     schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Where the job pings."},
			"created_at":   computed("When the check was made (RFC 3339)."),
			"last_ping_at": computed("When the last ping from the job arrived (RFC 3339); null until it first reports a run."),
			"run_started_at": computed("When the run in progress started (RFC 3339); null when none is. " +
				"With status `down`, the job is running again and the check comes back up if that run succeeds."),
			"next_deadline": computed("When the check goes down and alerts if no ping arrives before then (RFC 3339): the next expected run plus the grace period, " +
				"or, during a run, when the run must be over or ping again. A new check has one from the start. Null while the check is paused, or down with no run in progress."),
			"kubernetes": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "For a check the Kubernetes agent made: the CronJob it watches. Null otherwise.",
				Attributes: map[string]schema.Attribute{
					"cluster_id": computed("The cluster's id."),
					"cluster":    computed("The cluster's name."),
					"namespace":  computed("The CronJob's namespace."),
					"name":       computed("The CronJob's name."),
				},
			},
		},
	}
}

func (d *checkDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, resp)
}

func (d *checkDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg checkDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var c client.Check
	if !cfg.ID.IsNull() {
		var err error
		if c, err = d.client.GetCheck(ctx, cfg.ID.ValueString()); err != nil {
			apiError(&resp.Diagnostics, "read check", err)
			return
		}
	} else {
		list, err := d.client.ListChecks(ctx)
		if err != nil {
			apiError(&resp.Diagnostics, "list checks", err)
			return
		}
		var found []client.Check
		for _, x := range list {
			if x.Name == cfg.Name.ValueString() {
				found = append(found, x)
			}
		}
		if len(found) != 1 {
			resp.Diagnostics.AddError("Check not found",
				fmt.Sprintf("%d checks are named %q; the name must match exactly one. Use id instead.", len(found), cfg.Name.ValueString()))
			return
		}
		c = found[0]
	}
	none := emptySet(types.StringType) // for keywordsObject: empty lists, not null
	cfg.EmailKeywords = types.ObjectValueMust(keywordsAttrTypes, map[string]attrValue{"success": none, "fail": none, "start": none})
	cfg.fromAPI(ctx, c, &resp.Diagnostics)
	cfg.LastPingAt = timePtrString(c.LastPingAt)
	cfg.RunStartedAt = timePtrString(c.RunStartedAt)
	cfg.NextDeadline = timePtrString(c.NextDeadline)
	cfg.Kubernetes = types.ObjectNull(kubernetesAttrTypes)
	if k := c.Kubernetes; k != nil {
		obj, diags := types.ObjectValue(kubernetesAttrTypes, map[string]attrValue{
			"cluster_id": types.StringValue(k.ClusterID), "cluster": types.StringValue(k.Cluster),
			"namespace": types.StringValue(k.Namespace), "name": types.StringValue(k.Name),
		})
		resp.Diagnostics.Append(diags...)
		cfg.Kubernetes = obj
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

// ---- downbeat_channel ----

func newChannelDataSource() datasource.DataSource { return &channelDataSource{} }

type channelDataSource struct{ client *client.Client }

type channelDataModel struct {
	ID                types.String `tfsdk:"id"`
	Kind              types.String `tfsdk:"kind"`
	Name              types.String `tfsdk:"name"`
	IncludeRunDetails types.Bool   `tfsdk:"include_run_details"`
	Target            types.String `tfsdk:"target"`
	LastError         types.String `tfsdk:"last_error"`
	Checks            types.Int64  `tfsdk:"checks"`
	CreatedAt         types.String `tfsdk:"created_at"`
}

func (d *channelDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_channel"
}

func (d *channelDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an alert channel by id, or by name (and kind). Use it for Telegram chats, which are connected in the Downbeat interface, " +
			"and for channels managed elsewhere.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Optional: true, Computed: true, MarkdownDescription: "The channel's id. Give `id` or `name`.",
				Validators: []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))},
			},
			"name": schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "The channel's name. With `kind`, it must match exactly one channel."},
			"kind": schema.StringAttribute{
				Optional: true, Computed: true, MarkdownDescription: "`slack`, `telegram`, `ntfy`, `pushover` or `webhook`. Narrows a lookup by name.",
				Validators: []validator.String{stringvalidator.OneOf("slack", "telegram", "ntfy", "pushover", "webhook")},
			},
			"include_run_details": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether alerts to it also carry the link to the run and the end of its output, " +
				"which can hold things the channel's readers should not see."},
			"target":     schema.StringAttribute{Computed: true, MarkdownDescription: "Where it goes, shortened so that no secret part shows."},
			"last_error": schema.StringAttribute{Computed: true, MarkdownDescription: "The last delivery problem; null when the last one worked."},
			"checks":     schema.Int64Attribute{Computed: true, MarkdownDescription: "How many checks alert it."},
			"created_at": schema.StringAttribute{Computed: true, MarkdownDescription: "When it was added (RFC 3339)."},
		},
	}
}

func (d *channelDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, resp)
}

func (d *channelDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg channelDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := d.client.ListChannels(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "list channels", err)
		return
	}
	var found []client.Channel
	for _, c := range list {
		switch {
		case !cfg.ID.IsNull() && strconv.FormatInt(c.ID, 10) != cfg.ID.ValueString():
		case !cfg.Name.IsNull() && c.Name != cfg.Name.ValueString():
		case !cfg.Kind.IsNull() && c.Kind != cfg.Kind.ValueString():
		default:
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		resp.Diagnostics.AddError("Channel not found",
			fmt.Sprintf("%d channels match; give an id, or a name (and kind) that matches exactly one.", len(found)))
		return
	}
	c := found[0]
	cfg.ID = types.StringValue(strconv.FormatInt(c.ID, 10))
	cfg.Kind = types.StringValue(c.Kind)
	cfg.Name = types.StringValue(c.Name)
	cfg.IncludeRunDetails = types.BoolValue(c.IncludeRunDetails)
	cfg.Target = types.StringValue(c.Target)
	cfg.LastError = types.StringPointerValue(c.LastError)
	cfg.Checks = types.Int64Value(int64(c.Checks))
	cfg.CreatedAt = timeString(c.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

// ---- downbeat_me ----

func newMeDataSource() datasource.DataSource { return &meDataSource{} }

type meDataSource struct{ client *client.Client }

type meModel struct {
	Account          types.String `tfsdk:"account"`
	Role             types.String `tfsdk:"role"`
	Kind             types.String `tfsdk:"kind"`
	ServiceAccountID types.String `tfsdk:"service_account_id"`
	ServiceAccount   types.String `tfsdk:"service_account"`
	KeyID            types.String `tfsdk:"key_id"`
}

func (d *meDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_me"
}

func (d *meDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	c := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Who the provider's API key acts as: the account, the role and the key's service account.",
		Attributes: map[string]schema.Attribute{
			"account":            c("The account's name."),
			"role":               c("The role the key acts with: the lower of its own and its service account's."),
			"kind":               c("`service_account` for an API key."),
			"service_account_id": c("The key's service account."),
			"service_account":    c("The service account's name."),
			"key_id":             c("The key's id."),
		},
	}
}

func (d *meDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, resp)
}

func (d *meDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	me, err := d.client.Me(ctx)
	if err != nil {
		apiError(&resp.Diagnostics, "read the key's identity", err)
		return
	}
	opt := func(s string) types.String {
		if s == "" {
			return types.StringNull()
		}
		return types.StringValue(s)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, meModel{
		Account: types.StringValue(me.Account), Role: types.StringValue(me.Role), Kind: types.StringValue(me.Kind),
		ServiceAccountID: opt(me.ServiceAccountID), ServiceAccount: opt(me.ServiceAccount), KeyID: opt(me.KeyID),
	})...)
}
