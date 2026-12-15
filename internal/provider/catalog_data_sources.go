package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

type catalogBase struct{ client *client.Client }

func (b *catalogBase) configure(req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return
	}
	b.client = c
}

func (b *catalogBase) catalog(ctx context.Context, resp interface{ AddError(string, string) }) *client.Catalog {
	if b.client == nil {
		resp.AddError("Provider is not configured", "The provider settings are not known yet (for example they depend on a resource that is not created). Set api_key and api_url from known values or the environment.")
		return nil
	}
	cat, err := b.client.GetCatalog(ctx)
	if err != nil {
		resp.AddError("Could not read the Cloudvix catalog", err.Error())
		return nil
	}
	return cat
}

type locationsDS struct{ catalogBase }

func NewLocationsDataSource() datasource.DataSource { return &locationsDS{} }

type locationModel struct {
	Code             types.String `tfsdk:"code"`
	Country          types.String `tfsdk:"country"`
	City             types.String `tfsdk:"city"`
	TypicalMinutes   types.Int64  `tfsdk:"typical_minutes"`
	SlowAfterMinutes types.Int64  `tfsdk:"slow_after_minutes"`
}
type locationsModel struct {
	Locations []locationModel `tfsdk:"locations"`
}

func (d *locationsDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_locations"
}
func (d *locationsDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Locations where servers can be ordered.",
		Attributes: map[string]schema.Attribute{
			"locations": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"code":               schema.StringAttribute{Computed: true, Description: "Location code to use in `location`, e.g. `DE`."},
					"country":            schema.StringAttribute{Computed: true, Description: "Country of the location."},
					"city":               schema.StringAttribute{Computed: true, Description: "City of the location."},
					"typical_minutes":    schema.Int64Attribute{Computed: true, Description: "Usual minutes from order to `running`."},
					"slow_after_minutes": schema.Int64Attribute{Computed: true, Description: "After this many minutes without `running`, contact support."},
				}},
			},
		},
	}
}
func (d *locationsDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req, resp)
}
func (d *locationsDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	cat := d.catalog(ctx, &resp.Diagnostics)
	if cat == nil {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &locationsModel{Locations: flattenLocations(cat)})...)
}

func flattenLocations(cat *client.Catalog) []locationModel {
	out := make([]locationModel, 0, len(cat.Locations))
	for _, l := range cat.Locations {
		out = append(out, locationModel{
			Code: types.StringValue(l.Code), Country: types.StringValue(l.Country), City: types.StringValue(l.City),
			TypicalMinutes:   types.Int64Value(l.Provisioning.TypicalMinutes),
			SlowAfterMinutes: types.Int64Value(l.Provisioning.SlowAfterMinutes),
		})
	}
	return out
}

type imagesDS struct{ catalogBase }

func NewImagesDataSource() datasource.DataSource { return &imagesDS{} }

type imageModel struct {
	Slug      types.String `tfsdk:"slug"`
	Family    types.String `tfsdk:"family"`
	Version   types.String `tfsdk:"version"`
	Locations types.List   `tfsdk:"locations"`
}
type imagesModel struct {
	Images []imageModel `tfsdk:"images"`
}

func (d *imagesDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_images"
}
func (d *imagesDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Operating system images.",
		Attributes: map[string]schema.Attribute{
			"images": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"slug":      schema.StringAttribute{Computed: true, Description: "Value for `image`, e.g. `ubuntu-24.04`."},
					"family":    schema.StringAttribute{Computed: true, Description: "Operating system family."},
					"version":   schema.StringAttribute{Computed: true, Description: "Image version."},
					"locations": schema.ListAttribute{Computed: true, ElementType: types.StringType, Description: "Location codes where the image can be used."},
				}},
			},
		},
	}
}
func (d *imagesDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req, resp)
}
func (d *imagesDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	cat := d.catalog(ctx, &resp.Diagnostics)
	if cat == nil {
		return
	}
	out := make([]imageModel, 0, len(cat.Images))
	for _, im := range cat.Images {
		locs, diags := types.ListValueFrom(ctx, types.StringType, im.Locations)
		resp.Diagnostics.Append(diags...)
		out = append(out, imageModel{Slug: types.StringValue(im.Slug), Family: types.StringValue(im.Family), Version: types.StringValue(im.Version), Locations: locs})
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &imagesModel{Images: out})...)
}

type plansDS struct{ catalogBase }

func NewPlansDataSource() datasource.DataSource { return &plansDS{} }

type planModel struct {
	Code         types.String  `tfsdk:"code"`
	Name         types.String  `tfsdk:"name"`
	Family       types.String  `tfsdk:"family"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGB        types.Float64 `tfsdk:"ram_gb"`
	DiskGB       types.Int64   `tfsdk:"disk_gb"`
	DiskType     types.String  `tfsdk:"disk_type"`
	TrafficTB    types.Float64 `tfsdk:"traffic_tb"`
	PortMbps     types.Int64   `tfsdk:"port_mbps"`
	Currency     types.String  `tfsdk:"currency"`
	PriceHourly  types.String  `tfsdk:"price_hourly"`
	PriceDaily   types.String  `tfsdk:"price_daily"`
	PriceMonthly types.String  `tfsdk:"price_monthly"`
	PriceYearly  types.String  `tfsdk:"price_yearly"`
	Availability types.Map     `tfsdk:"availability"`
}
type plansModel struct {
	Plans []planModel `tfsdk:"plans"`
}

func (d *plansDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_plans"
}
func (d *plansDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.Attribute { return schema.StringAttribute{Computed: true, Description: desc} }
	resp.Schema = schema.Schema{
		Description: "Server plans with prices. Prices are strings in euros, exactly as the API shows them. Only `hourly` and `daily` billing can be ordered with Terraform.",
		Attributes: map[string]schema.Attribute{
			"plans": schema.ListNestedAttribute{
				Computed: true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"code":          str("Value for `plan`."),
					"name":          str("Name to show people."),
					"family":        str("`regular`, `storage`, `budget` or `core`."),
					"vcpu":          schema.Int64Attribute{Computed: true, Description: "Number of vCPUs."},
					"ram_gb":        schema.Float64Attribute{Computed: true, Description: "Memory in GB."},
					"disk_gb":       schema.Int64Attribute{Computed: true, Description: "Disk size in GB."},
					"disk_type":     str("`nvme` or `ssd`."),
					"traffic_tb":    schema.Float64Attribute{Computed: true, Description: "Included traffic in TB."},
					"port_mbps":     schema.Int64Attribute{Computed: true, Description: "Port speed in Mbps."},
					"currency":      str("Always `EUR`."),
					"price_hourly":  str("Price per hour, in euros."),
					"price_daily":   str("Price per day, in euros."),
					"price_monthly": str("Price per month (card subscription, not orderable with Terraform)."),
					"price_yearly":  str("Price per year (card subscription, not orderable with Terraform)."),
					"availability": schema.MapAttribute{Computed: true, ElementType: types.StringType,
						Description: "Location code to `available`, `out_of_stock` or `unavailable`."},
				}},
			},
		},
	}
}
func (d *plansDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req, resp)
}
func (d *plansDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	cat := d.catalog(ctx, &resp.Diagnostics)
	if cat == nil {
		return
	}
	out := make([]planModel, 0, len(cat.Plans))
	for _, p := range cat.Plans {
		av, diags := types.MapValueFrom(ctx, types.StringType, p.Availability)
		resp.Diagnostics.Append(diags...)
		out = append(out, planModel{
			Code: types.StringValue(p.Code), Name: types.StringValue(p.Name), Family: types.StringValue(p.Family),
			VCPU: types.Int64Value(p.VCPU), RAMGB: types.Float64Value(p.RAMGB), DiskGB: types.Int64Value(p.DiskGB),
			DiskType: types.StringValue(p.DiskType), TrafficTB: types.Float64Value(p.TrafficT), PortMbps: types.Int64Value(p.PortMbps),
			Currency: types.StringValue(p.Prices.Currency), PriceHourly: types.StringValue(p.Prices.Hourly),
			PriceDaily: types.StringValue(p.Prices.Daily), PriceMonthly: types.StringValue(p.Prices.Monthly),
			PriceYearly: types.StringValue(p.Prices.Yearly), Availability: av,
		})
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plansModel{Plans: out})...)
}
