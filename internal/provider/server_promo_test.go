package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func promoServer(code string) serverModel {
	m := srvPlan("DE", "ubuntu-24.04", "cvx-core-2")
	m.PromoCode = types.StringValue(code)
	return m
}

func runningWithPromo(t *testing.T, f *fakeCloud) (*serverResource, resource.SchemaResponse, serverModel) {
	t.Helper()
	r, sr := newServerResource(t, f, "")
	created := doCreate(t, r, sr, promoServer("WELCOME20"))
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	return r, sr, stored(t, created.State)
}

func TestPromoCodeIsSentWithTheOrder(t *testing.T) {
	f := upgradeFake()
	_, _, state := runningWithPromo(t, f)
	if len(f.orderBodies) != 1 || f.orderBodies[0].PromoCode == nil || *f.orderBodies[0].PromoCode != "WELCOME20" {
		t.Fatalf("the order must carry the code, got %+v", f.orderBodies)
	}
	if state.PromoCode.ValueString() != "WELCOME20" {
		t.Fatalf("promo_code in state = %v", state.PromoCode)
	}
	if len(f.estimatePromos) != 0 {
		t.Fatalf("the price check before a new order does not spend a code check: %v", f.estimatePromos)
	}

	g := upgradeFake()
	r, sr := newServerResource(t, g, "")
	doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if len(g.orderBodies) != 1 || g.orderBodies[0].PromoCode != nil {
		t.Fatalf("no code, no field: %+v", g.orderBodies)
	}
}

func TestPromoCodeRefusalIsShownAndNothingIsOrdered(t *testing.T) {
	for _, code := range []string{"promo_invalid", "promo_used", "promo_expired", "promo_disabled"} {
		f := &fakeCloud{servers: map[string]*client.Server{}, promoRefusal: code}
		r, sr := newServerResource(t, f, "")
		resp := doCreate(t, r, sr, promoServer("WELCOME20"))
		if !resp.Diagnostics.HasError() || f.orders != 0 || !resp.State.Raw.IsNull() {
			t.Fatalf("%s: nothing may be ordered: %v", code, resp.Diagnostics)
		}
		d := resp.Diagnostics.Errors()[0]
		if d.Summary() != "The promo code cannot be used" || !strings.Contains(d.Detail(), code) || !strings.Contains(d.Detail(), "Nothing was ordered") {
			t.Fatalf("%s: unclear error %q %q", code, d.Summary(), d.Detail())
		}
	}
}

func TestPromoCodeDoesNotLoosenMaxHourlyPrice(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}}
	r, sr := newServerResource(t, f, "0.005")
	resp := doCreate(t, r, sr, promoServer("WELCOME20"))
	if !resp.Diagnostics.HasError() || len(f.orderBodies) != 0 {
		t.Fatalf("the price without the discount is over the limit: %v", resp.Diagnostics)
	}
}

func TestPromoCodeChangeLeavesTheServerAlone(t *testing.T) {
	for name, next := range map[string]types.String{"changed": types.StringValue("OTHER10"), "removed": types.StringNull()} {
		t.Run(name, func(t *testing.T) {
			f := upgradeFake()
			r, sr, state := runningWithPromo(t, f)
			want := planned(state, "cvx-core-2")
			want.PromoCode = next
			mp := modify(t, r, sr, state, want)
			if mp.Diagnostics.HasError() || len(mp.RequiresReplace) != 0 {
				t.Fatalf("no replacement: %v %v", mp.Diagnostics, mp.RequiresReplace)
			}
			up := update(t, r, sr, state, want)
			if up.Diagnostics.HasError() {
				t.Fatal(up.Diagnostics)
			}
			got := stored(t, up.State)
			if !got.PromoCode.Equal(next) || !got.ID.Equal(state.ID) {
				t.Fatalf("state keeps what the config says, got %v", got.PromoCode)
			}
			if f.orders != 1 || len(f.actions) != 0 || len(f.planBodies) != 0 || len(f.deleted) != 0 || len(f.estimatePromos) != 0 {
				t.Fatalf("the server must not be touched: orders=%d actions=%v plan=%v deleted=%v", f.orders, f.actions, f.planBodies, f.deleted)
			}
			rr := resource.ReadResponse{State: up.State}
			r.Read(context.Background(), resource.ReadRequest{State: up.State}, &rr)
			if got := stored(t, rr.State); !got.PromoCode.Equal(next) {
				t.Fatalf("refresh keeps it, got %v", got.PromoCode)
			}
		})
	}
}

func TestPromoCodeIsKeptThroughAPlanUpgrade(t *testing.T) {
	f := upgradeFake()
	r, sr, state := runningWithPromo(t, f)
	next := planned(state, "cvx-core-4")
	next.PromoCode = types.StringValue("OTHER10")
	up := update(t, r, sr, state, next)
	if up.Diagnostics.HasError() {
		t.Fatal(up.Diagnostics)
	}
	if got := stored(t, up.State); got.PromoCode.ValueString() != "OTHER10" || got.Plan.ValueString() != "cvx-core-4" {
		t.Fatalf("unexpected %v %v", got.PromoCode, got.Plan)
	}
}

func TestNoReplacementWithAPromoCodeThatNoLongerWorks(t *testing.T) {
	for name, change := range map[string]func(*serverModel){
		"new name":     func(m *serverModel) { m.Name = types.StringValue("web-2") },
		"smaller plan": func(m *serverModel) { m.Plan = types.StringValue("cvx-core-1") },
	} {
		t.Run(name, func(t *testing.T) {
			f := upgradeFake()
			r, sr, state := runningWithPromo(t, f)
			f.promoRefusal = "promo_used"
			next := planned(state, "cvx-core-2")
			change(&next)
			mp := modify(t, r, sr, state, next)
			if !mp.Diagnostics.HasError() || len(mp.RequiresReplace) != 0 {
				t.Fatalf("nothing is destroyed: %v %v", mp.Diagnostics, mp.RequiresReplace)
			}
			if !strings.Contains(mp.Diagnostics.Errors()[0].Detail(), "promo_used") {
				t.Fatalf("got %v", mp.Diagnostics)
			}

			next.PromoCode = types.StringNull()
			if again := modify(t, r, sr, state, next); again.Diagnostics.HasError() {
				t.Fatalf("without the code the replacement goes on: %v", again.Diagnostics)
			}
		})
	}
}
