package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func configured(c *client.Client, diags *diag.Diagnostics) bool {
	if c == nil {
		diags.AddError("Provider is not configured", "The provider settings are not known yet (for example they depend on a resource that is not created). Set api_key and api_url from known values or the environment.")
		return false
	}
	return true
}

func addReadError(diags *diag.Diagnostics, what, right string, err error) {
	var ae *client.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusForbidden && ae.Code == "permission_denied" {
		diags.AddError(fmt.Sprintf("The API key may not read the %s", what),
			fmt.Sprintf("This data source needs the `%s` right. Rights cannot be added to an existing key: create a new key with it in the Cloudvix console and update CLOUDVIX_API_KEY. %s", right, err.Error()))
		return
	}
	diags.AddError(fmt.Sprintf("Could not read the %s", what), err.Error())
}

func resellerPercent(r *client.Reseller) types.Float64 {
	if r == nil {
		return types.Float64Null()
	}
	return types.Float64Value(r.DiscountPercent)
}

const resellerDescription = "Reseller discount in percent that the account is charged now. Null when the reseller price does not apply."

type accountDS struct{ catalogBase }

func NewAccountDataSource() datasource.DataSource { return &accountDS{} }

type accountModel struct {
	ID                      types.String  `tfsdk:"id"`
	Email                   types.String  `tfsdk:"email"`
	Locale                  types.String  `tfsdk:"locale"`
	CreatedAt               types.String  `tfsdk:"created_at"`
	ServerLimit             types.Int64   `tfsdk:"server_limit"`
	ResellerDiscountPercent types.Float64 `tfsdk:"reseller_discount_percent"`
}

func (d *accountDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_account"
}

func (d *accountDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.Attribute { return schema.StringAttribute{Computed: true, Description: desc} }
	resp.Schema = schema.Schema{
		Description: "The account that owns the API key. Needs the `read` right. The values, including the email address, are stored in the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"id":         str("Account id."),
			"email":      str("Email address of the account."),
			"locale":     str("Language of emails and messages: `en`, `de`, `nl` or `fr`."),
			"created_at": str("When the account was created (UTC)."),
			"server_limit": schema.Int64Attribute{Computed: true,
				Description: "Most servers the account may have at once, or null when the account has no limit. A server limit set on the API key applies on top of it."},
			"reseller_discount_percent": schema.Float64Attribute{Computed: true, Description: resellerDescription},
		},
	}
}

func (d *accountDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req, resp)
}

func (d *accountDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configured(d.client, &resp.Diagnostics) {
		return
	}
	a, err := d.client.GetAccount(ctx)
	if err != nil {
		addReadError(&resp.Diagnostics, "account", "read", err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &accountModel{
		ID: types.StringValue(a.ID), Email: types.StringValue(a.Email), Locale: types.StringValue(a.Locale),
		CreatedAt: types.StringValue(a.CreatedAt), ServerLimit: types.Int64PointerValue(a.ServerLimit),
		ResellerDiscountPercent: resellerPercent(a.Reseller),
	})...)
}

type balanceDS struct{ catalogBase }

func NewBalanceDataSource() datasource.DataSource { return &balanceDS{} }

type balanceModel struct {
	Currency                types.String  `tfsdk:"currency"`
	Balance                 types.String  `tfsdk:"balance"`
	OwnBalance              types.String  `tfsdk:"own_balance"`
	BonusBalance            types.String  `tfsdk:"bonus_balance"`
	DaysLeft                types.Int64   `tfsdk:"days_left"`
	DailyBurn               types.String  `tfsdk:"daily_burn"`
	ProjectedMonth          types.String  `tfsdk:"projected_month"`
	Capped                  types.Bool    `tfsdk:"capped"`
	AutoTopUpEnabled        types.Bool    `tfsdk:"auto_top_up_enabled"`
	ResellerDiscountPercent types.Float64 `tfsdk:"reseller_discount_percent"`
}

func (d *balanceDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_balance"
}

func (d *balanceDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.Attribute { return schema.StringAttribute{Computed: true, Description: desc} }
	resp.Schema = schema.Schema{
		Description: "The prepaid balance that pays hourly and daily servers, read fresh on every plan. Needs the `billing:read` right, which the \"CI / Terraform\" key preset does not include. Amounts are strings in euros, exactly as the API shows them, and are stored in the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"currency":      str("Always `EUR`."),
			"balance":       str("Balance servers can spend, in euros. Negative when usage went past zero."),
			"own_balance":   str("Own money from card top-ups, in euros."),
			"bonus_balance": str("Bonus credits, in euros. Spendable on servers only."),
			"days_left": schema.Int64Attribute{Computed: true,
				Description: "Whole days the balance lasts at the current spending; 0 at or below zero, null when nothing is billed."},
			"daily_burn":      str("What the hourly and daily servers take from the balance per day, in euros."),
			"projected_month": str("What these servers cost in a 30-day month at full use, each capped at its plan's monthly price, in euros."),
			"capped": schema.BoolAttribute{Computed: true,
				Description: "True when at least one server reaches its monthly price within that month."},
			"auto_top_up_enabled": schema.BoolAttribute{Computed: true,
				Description: "Whether the card is charged when the balance runs low. Null when auto top-up is not set up or not available."},
			"reseller_discount_percent": schema.Float64Attribute{Computed: true, Description: resellerDescription},
		},
	}
}

func (d *balanceDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.configure(req, resp)
}

func (d *balanceDS) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !configured(d.client, &resp.Diagnostics) {
		return
	}
	b, err := d.client.GetBalance(ctx)
	if err != nil {
		addReadError(&resp.Diagnostics, "balance", "billing:read", err)
		return
	}
	autoTopUp := types.BoolNull()
	if b.AutoTopUp != nil {
		autoTopUp = types.BoolValue(b.AutoTopUp.Enabled)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &balanceModel{
		Currency: types.StringValue(b.Currency), Balance: types.StringValue(b.Balance),
		OwnBalance: types.StringValue(b.OwnBalance), BonusBalance: types.StringValue(b.BonusBalance),
		DaysLeft: types.Int64PointerValue(b.Runway.DaysLeft), DailyBurn: types.StringValue(b.Runway.DailyBurn),
		ProjectedMonth: types.StringValue(b.Runway.ProjectedMonth), Capped: types.BoolValue(b.Runway.Capped),
		AutoTopUpEnabled: autoTopUp, ResellerDiscountPercent: resellerPercent(b.Reseller),
	})...)
}
