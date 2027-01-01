package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func readDS(t *testing.T, d datasource.DataSource, path string, status int, body string) datasource.ReadResponse {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(srv.URL, "cvx_x", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var conf datasource.ConfigureResponse
	d.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: c}, &conf)
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	empty := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: empty}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: empty}}, &resp)
	return resp
}

func TestAccountDataSource(t *testing.T) {
	for _, tc := range []struct {
		body     string
		limit    int64
		noLimit  bool
		discount float64
		reseller bool
	}{
		{body: `{"id":"a1","email":"user@example.com","locale":"de","created_at":"2026-12-10T10:00:00.000Z","server_limit":25,"added_later":true}`, limit: 25},
		{body: `{"id":"a1","email":"user@example.com","locale":"de","created_at":"2026-12-10T10:00:00.000Z","server_limit":null,"reseller":{"discount_percent":15}}`, noLimit: true, reseller: true, discount: 15},
	} {
		resp := readDS(t, NewAccountDataSource(), "/account", 200, tc.body)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var m accountModel
		if d := resp.State.Get(context.Background(), &m); d.HasError() {
			t.Fatal(d)
		}
		if m.ID.ValueString() != "a1" || m.Email.ValueString() != "user@example.com" || m.Locale.ValueString() != "de" || m.CreatedAt.ValueString() != "2026-12-10T10:00:00.000Z" {
			t.Fatalf("bad account %+v", m)
		}
		if m.ServerLimit.IsNull() != tc.noLimit || m.ServerLimit.ValueInt64() != tc.limit {
			t.Fatalf("bad server_limit %v", m.ServerLimit)
		}
		if m.ResellerDiscountPercent.IsNull() == tc.reseller || m.ResellerDiscountPercent.ValueFloat64() != tc.discount {
			t.Fatalf("bad discount %v", m.ResellerDiscountPercent)
		}
	}
}

func TestBalanceDataSource(t *testing.T) {
	body := `{"currency":"EUR","balance":"12.50","own_balance":"10.00","bonus_balance":"2.50","usage":{"per_day":"0.50","per_month":"15.00","days_left":25},"runway":{"days_left":25,"daily_burn":"0.50","projected_month":"15.00","capped":true},"auto_top_up":{"enabled":true,"threshold":"5.00","amount":"10.00","card":{"brand":"visa","last4":"4242","expires":"2030-01"},"disabled_reason":null}}`
	resp := readDS(t, NewBalanceDataSource(), "/balance", 200, body)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var m balanceModel
	if d := resp.State.Get(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	if m.Currency.ValueString() != "EUR" || m.Balance.ValueString() != "12.50" || m.OwnBalance.ValueString() != "10.00" || m.BonusBalance.ValueString() != "2.50" ||
		m.DaysLeft.ValueInt64() != 25 || m.DailyBurn.ValueString() != "0.50" || m.ProjectedMonth.ValueString() != "15.00" || !m.Capped.ValueBool() ||
		!m.AutoTopUpEnabled.ValueBool() || !m.ResellerDiscountPercent.IsNull() {
		t.Fatalf("bad balance %+v", m)
	}
	if strings.Contains(resp.State.Raw.String(), "4242") {
		t.Fatal("card data must not reach the state")
	}

	resp = readDS(t, NewBalanceDataSource(), "/balance", 200, `{"currency":"EUR","balance":"-0.10","own_balance":"-0.10","bonus_balance":"0.00","usage":null,"runway":{"days_left":null,"daily_burn":"0.00","projected_month":"0.00","capped":false},"auto_top_up":null}`)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if d := resp.State.Get(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	if !m.DaysLeft.IsNull() || !m.AutoTopUpEnabled.IsNull() || m.Balance.ValueString() != "-0.10" {
		t.Fatalf("bad empty balance %+v", m)
	}
}

func TestAccountAndBalanceRefusals(t *testing.T) {
	for _, tc := range []struct {
		ds             datasource.DataSource
		path, right    string
		summary, other string
	}{
		{NewAccountDataSource(), "/account", "`read`", "The API key may not read the account", "Could not read the account"},
		{NewBalanceDataSource(), "/balance", "`billing:read`", "The API key may not read the balance", "Could not read the balance"},
	} {
		resp := readDS(t, tc.ds, tc.path, 403, `{"error":{"code":"permission_denied","message":"This API key does not have the right."}}`)
		if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
			t.Fatalf("%s: must fail without state", tc.path)
		}
		d := resp.Diagnostics.Errors()[0]
		if d.Summary() != tc.summary || !strings.Contains(d.Detail(), tc.right) || !strings.Contains(d.Detail(), "HTTP 403") {
			t.Fatalf("%s: %s: %s", tc.path, d.Summary(), d.Detail())
		}
		resp = readDS(t, tc.ds, tc.path, 403, `{"error":{"code":"ip_not_allowed","message":"Not from this address."}}`)
		d = resp.Diagnostics.Errors()[0]
		if d.Summary() != tc.other || !strings.Contains(d.Detail(), "ip_not_allowed") || strings.Contains(d.Detail(), "right") {
			t.Fatalf("%s: %s: %s", tc.path, d.Summary(), d.Detail())
		}
	}
}
