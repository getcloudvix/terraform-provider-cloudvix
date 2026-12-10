// Package provider is the Terraform / OpenTofu provider for Cloudvix.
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

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

var _ provider.Provider = &cloudvixProvider{}

type cloudvixProvider struct{ version string }

// New returns the provider factory used by main and by tests.
func New(version string) func() provider.Provider {
	return func() provider.Provider { return &cloudvixProvider{version: version} }
}

type providerModel struct {
	APIKey         types.String `tfsdk:"api_key"`
	APIURL         types.String `tfsdk:"api_url"`
	MaxHourlyPrice types.String `tfsdk:"max_hourly_price"`
}

func (p *cloudvixProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "cloudvix"
	resp.Version = p.version
}

func (p *cloudvixProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Order and manage Cloudvix virtual servers. Use a dedicated API key per project, with only the rights the configuration needs.",
		Attributes: map[string]schema.Attribute{
			"api_key": schema.StringAttribute{
				Description: "API key (`cvx_...`) created in the Cloudvix console. Can also be set with the `CLOUDVIX_API_KEY` environment variable. Prefer the environment variable so the key stays out of your files.",
				Optional:    true,
				Sensitive:   true,
			},
			"api_url": schema.StringAttribute{
				Description: "API address. Default `https://api.cloudvix.com/v1`; also `CLOUDVIX_API_URL`. Must be https.",
				Optional:    true,
			},
			"max_hourly_price": schema.StringAttribute{
				Description: "Safety limit in euros: a server whose hourly price is higher is not ordered (checked with the price estimate before every order). Example `\"0.05\"`. Also `CLOUDVIX_MAX_HOURLY_PRICE`.",
				Optional:    true,
			},
		},
	}
}

func (p *cloudvixProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Values known only after apply cannot be used to build a client yet.
	if cfg.APIKey.IsUnknown() || cfg.APIURL.IsUnknown() || cfg.MaxHourlyPrice.IsUnknown() {
		return
	}
	key := os.Getenv("CLOUDVIX_API_KEY")
	if !cfg.APIKey.IsNull() {
		key = cfg.APIKey.ValueString()
	}
	url := os.Getenv("CLOUDVIX_API_URL")
	if !cfg.APIURL.IsNull() {
		url = cfg.APIURL.ValueString()
	}
	maxPrice := os.Getenv("CLOUDVIX_MAX_HOURLY_PRICE")
	if !cfg.MaxHourlyPrice.IsNull() {
		maxPrice = cfg.MaxHourlyPrice.ValueString()
	}
	if key == "" {
		resp.Diagnostics.AddError("Missing API key",
			"Set the `api_key` provider argument or the CLOUDVIX_API_KEY environment variable. Create a key in the Cloudvix console under API and MCP.")
		return
	}
	c, err := client.New(url, key, p.version)
	if err != nil {
		resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
		return
	}
	if err := c.SetMaxHourlyPrice(maxPrice); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("max_hourly_price"), "Invalid max_hourly_price", err.Error())
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *cloudvixProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewSSHKeyResource, NewServerResource, NewSnapshotResource}
}

func (p *cloudvixProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{NewLocationsDataSource, NewImagesDataSource, NewPlansDataSource, NewSSHKeyDataSource}
}
