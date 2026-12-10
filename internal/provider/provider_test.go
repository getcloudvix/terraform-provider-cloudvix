package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func TestProviderSchemaIsValid(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	var sr provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(ctx); d.HasError() {
		t.Fatal(d)
	}
	if !sr.Schema.Attributes["api_key"].IsSensitive() {
		t.Fatal("api_key must be sensitive")
	}
	for _, f := range p.Resources(ctx) {
		r := f()
		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		if d := s.Schema.ValidateImplementation(ctx); d.HasError() {
			t.Fatal(d)
		}
	}
	for _, f := range p.DataSources(ctx) {
		ds := f()
		var s datasource.SchemaResponse
		ds.Schema(ctx, datasource.SchemaRequest{}, &s)
		if d := s.Schema.ValidateImplementation(ctx); d.HasError() {
			t.Fatal(d)
		}
	}
}

func configure(t *testing.T, key, url string) provider.ConfigureResponse {
	t.Helper()
	ctx := context.Background()
	p := New("test")()
	var sr provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sr)
	obj := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"api_key": tftypes.String, "api_url": tftypes.String, "max_hourly_price": tftypes.String}}
	val := func(s string) tftypes.Value {
		if s == "" {
			return tftypes.NewValue(tftypes.String, nil)
		}
		return tftypes.NewValue(tftypes.String, s)
	}
	cfg := tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(obj, map[string]tftypes.Value{"api_key": val(key), "api_url": val(url), "max_hourly_price": val("")})}
	var resp provider.ConfigureResponse
	p.Configure(ctx, provider.ConfigureRequest{Config: cfg}, &resp)
	return resp
}

func TestConfigureNeedsKey(t *testing.T) {
	t.Setenv("CLOUDVIX_API_KEY", "")
	resp := configure(t, "", "")
	if !resp.Diagnostics.HasError() {
		t.Fatal("missing key must be an error")
	}
}

func TestConfigureRefusesPlainHTTP(t *testing.T) {
	resp := configure(t, "cvx_x", "http://example.com/v1")
	if !resp.Diagnostics.HasError() {
		t.Fatal("plain http must be refused")
	}
}

func TestConfigureFromEnvAndPlansRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"locations":[{"code":"DE","country":"Germany","city":"Frankfurt","provisioning":{"typical_minutes":3,"slow_after_minutes":15,"measured":true}}],"images":[{"slug":"ubuntu-24.04","family":"ubuntu","version":"24.04","locations":["DE"]}],"plans":[{"code":"cvx-core-2","plan_name":"Core 2","plan_line":"Core","family":"core","cpu":"amd","vcpu":2,"ram_gb":4,"disk_gb":40,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"5","yearly":"50"},"availability":{"DE":"available"}}],"api_billing":["hourly"]}`))
	}))
	defer srv.Close()
	t.Setenv("CLOUDVIX_API_KEY", "cvx_env")
	t.Setenv("CLOUDVIX_API_URL", srv.URL)
	resp := configure(t, "", "")
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	c, ok := resp.DataSourceData.(*client.Client)
	if !ok || c == nil {
		t.Fatalf("no client in data source data: %T", resp.DataSourceData)
	}
	cat, err := c.GetCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	locs := flattenLocations(cat)
	if len(locs) != 1 || locs[0].Code.ValueString() != "DE" || locs[0].TypicalMinutes.ValueInt64() != 3 {
		t.Fatalf("bad locations %+v", locs)
	}
}
