// Package provider implements the Downbeat Terraform provider.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/client"
)

var _ provider.Provider = (*downbeatProvider)(nil)

// New returns a function that makes the provider, for providerserver.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &downbeatProvider{version: version} }
}

type downbeatProvider struct {
	version string
}

type providerModel struct {
	BaseURL types.String `tfsdk:"base_url"`
	APIKey  types.String `tfsdk:"api_key"`
}

func (p *downbeatProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "downbeat"
	resp.Version = p.version
}

func (p *downbeatProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [Downbeat](https://downbeat.sh) checks, alert channels, maintenance windows, status pages, people and service accounts as code. " +
			"Authenticate with an API key of a service account (Settings → Service accounts). " +
			"Managing checks, channels, maintenance windows and status pages needs an `editor` key; people, service accounts, API keys and the account's name need `admin`. " +
			"The plan and payments can only be changed in the interface.",
		Attributes: map[string]schema.Attribute{
			"base_url": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Address of the Downbeat API. Defaults to the `DOWNBEAT_BASE_URL` environment variable, then `" +
					client.DefaultBaseURL + "`.",
			},
			"api_key": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "API key (`dbk_...`). Defaults to the `DOWNBEAT_API_KEY` environment variable.",
			},
		},
	}
}

func (p *downbeatProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.BaseURL.IsUnknown() || cfg.APIKey.IsUnknown() {
		resp.Diagnostics.AddError("Unknown provider configuration",
			"base_url and api_key must be known when the plan is made; they cannot come from a resource created in the same run.")
		return
	}
	baseURL := os.Getenv("DOWNBEAT_BASE_URL")
	if !cfg.BaseURL.IsNull() {
		baseURL = cfg.BaseURL.ValueString()
	}
	apiKey := os.Getenv("DOWNBEAT_API_KEY")
	if !cfg.APIKey.IsNull() {
		apiKey = cfg.APIKey.ValueString()
	}
	if apiKey == "" {
		resp.Diagnostics.AddAttributeError(path.Root("api_key"), "Missing API key",
			"Set api_key in the provider block or the DOWNBEAT_API_KEY environment variable. Make a key under Settings → Service accounts.")
		return
	}
	c := client.New(baseURL, apiKey, "terraform-provider-downbeat/"+p.version)
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *downbeatProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newCheckResource,
		newChannelResource,
		newServiceAccountResource,
		newAPIKeyResource,
		newWindowResource,
		newStatusPageResource,
		newMemberResource,
		newAlertEmailResource,
		newAccountResource,
	}
}

func (p *downbeatProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newCheckDataSource,
		newChannelDataSource,
		newMeDataSource,
		newClusterDataSource,
	}
}
