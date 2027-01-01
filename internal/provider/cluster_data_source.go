package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

func newClusterDataSource() datasource.DataSource { return &clusterDataSource{} }

type clusterDataSource struct{ client *client.Client }

type clusterDataModel struct {
	ID           types.String        `tfsdk:"id"`
	Name         types.String        `tfsdk:"name"`
	AgentVersion types.String        `tfsdk:"agent_version"`
	LastSyncAt   types.String        `tfsdk:"last_sync_at"`
	Checks       types.Int64         `tfsdk:"checks"`
	CreatedAt    types.String        `tfsdk:"created_at"`
	Agents       []clusterAgentModel `tfsdk:"agents"`
}

type clusterAgentModel struct {
	ID           types.String          `tfsdk:"id"`
	Namespaces   []types.String        `tfsdk:"namespaces"`
	Version      types.String          `tfsdk:"version"`
	State        types.String          `tfsdk:"state"`
	LastSyncAt   types.String          `tfsdk:"last_sync_at"`
	Checks       types.Int64           `tfsdk:"checks"`
	SkippedCount types.Int64           `tfsdk:"skipped_count"`
	Skipped      []skippedCronJobModel `tfsdk:"skipped"`
}

type skippedCronJobModel struct {
	Namespace types.String `tfsdk:"namespace"`
	Name      types.String `tfsdk:"name"`
	Reason    types.String `tfsdk:"reason"`
}

func (d *clusterDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cluster"
}

func (d *clusterDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	text := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	number := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a Kubernetes cluster that the Downbeat agent reports for, by id or by name: how many checks watch its CronJobs, " +
			"its agents, and the CronJobs that got no check. Needs a `viewer` key.\n\n" +
			"There is no cluster resource: the agent makes the cluster when it first reports. Install the agent with its Helm chart.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Optional: true, Computed: true, MarkdownDescription: "The cluster's id. Give `id` or `name`.",
				Validators: []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("name"))},
			},
			"name":          schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "The name the agent reports, set in its Helm values."},
			"agent_version": text("Version of the agent that reported last."),
			"last_sync_at":  text("When an agent last reported (RFC 3339); null if none has."),
			"checks":        number("How many checks watch its CronJobs."),
			"created_at":    text("When an agent first reported (RFC 3339)."),
			"agents": schema.ListNestedAttribute{
				Computed: true,
				MarkdownDescription: "The agents that report for it. Most clusters have one; there can be more, each for its own namespaces. " +
					"Empty until the first report.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":         text("The agent's id. An agent that is set up with other namespaces is another agent."),
					"namespaces": schema.ListAttribute{ElementType: types.StringType, Computed: true, MarkdownDescription: "The namespaces it watches; empty for all."},
					"version":    text("Its version."),
					"state": text("`reporting`; `late`: no report for longer than it may take; or `silent`: Downbeat has given up waiting. " +
						"New values can be added."),
					"last_sync_at":  text("When it last reported (RFC 3339)."),
					"checks":        number("How many checks watch CronJobs in its namespaces."),
					"skipped_count": number("How many CronJobs of its last report got no check."),
					"skipped": schema.ListNestedAttribute{
						Computed: true, MarkdownDescription: "Those CronJobs, by namespace and name; the first 100.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"namespace": text("The CronJob's namespace."),
							"name":      text("The CronJob's name."),
							"reason":    text("Why it has no check."),
						}},
					},
				}},
			},
		},
	}
}

func (d *clusterDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = dataSourceClient(req, resp)
}

func (d *clusterDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg clusterDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var c client.Cluster
	if !cfg.ID.IsNull() {
		var err error
		if c, err = d.client.GetCluster(ctx, cfg.ID.ValueString()); err != nil {
			apiError(&resp.Diagnostics, "read cluster", err)
			return
		}
	} else {
		list, err := d.client.ListClusters(ctx)
		if err != nil {
			apiError(&resp.Diagnostics, "list clusters", err)
			return
		}
		for _, x := range list {
			if x.Name == cfg.Name.ValueString() {
				c = x
			}
		}
		if c.ID == "" {
			resp.Diagnostics.AddError("Cluster not found", fmt.Sprintf("No cluster is named %q. A cluster appears once its agent has reported.", cfg.Name.ValueString()))
			return
		}
	}
	out := clusterDataModel{
		ID: types.StringValue(c.ID), Name: types.StringValue(c.Name), AgentVersion: types.StringValue(c.AgentVersion),
		LastSyncAt: timePtrString(c.LastSyncAt), Checks: types.Int64Value(c.Checks), CreatedAt: timeString(c.CreatedAt),
		Agents: []clusterAgentModel{}, // empty, not null
	}
	for _, a := range c.Agents {
		agent := clusterAgentModel{
			ID: types.StringValue(a.ID), Namespaces: []types.String{}, Version: types.StringValue(a.Version), State: types.StringValue(a.State),
			LastSyncAt: timePtrString(a.LastSyncAt), Checks: types.Int64Value(a.Checks),
			SkippedCount: types.Int64Value(a.SkippedCount), Skipped: []skippedCronJobModel{},
		}
		for _, ns := range a.Namespaces {
			agent.Namespaces = append(agent.Namespaces, types.StringValue(ns))
		}
		for _, s := range a.Skipped {
			agent.Skipped = append(agent.Skipped, skippedCronJobModel{
				Namespace: types.StringValue(s.Namespace), Name: types.StringValue(s.Name), Reason: types.StringValue(s.Reason)})
		}
		out.Agents = append(out.Agents, agent)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, out)...)
}
