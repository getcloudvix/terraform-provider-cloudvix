package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func upgradeFake() *fakeCloud {
	return &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"},
		planOptions: []client.PlanOption{{Plan: "cvx-core-4", PricePerHour: "0.0200"}}}
}

func running(t *testing.T, f *fakeCloud, maxPrice string) (*serverResource, resource.SchemaResponse, serverModel) {
	t.Helper()
	r, sr := newServerResource(t, f, maxPrice)
	created := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	var state serverModel
	if d := created.State.Get(context.Background(), &state); d.HasError() {
		t.Fatal(d)
	}
	return r, sr, state
}

func planned(state serverModel, plan string) serverModel {
	m := state
	m.Plan = types.StringValue(plan)
	m.Status, m.IPv4, m.Hostname = types.StringUnknown(), types.StringUnknown(), types.StringUnknown()
	m.PriceHourly, m.PriceDaily = types.StringUnknown(), types.StringUnknown()
	return m
}

func modify(t *testing.T, r *serverResource, sr resource.SchemaResponse, state, next serverModel) resource.ModifyPlanResponse {
	t.Helper()
	p := planForServer(t, sr, next)
	resp := resource.ModifyPlanResponse{Plan: p}
	r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{State: stateForServer(t, sr, state), Plan: p}, &resp)
	return resp
}

func update(t *testing.T, r *serverResource, sr resource.SchemaResponse, state, next serverModel) resource.UpdateResponse {
	t.Helper()
	resp := resource.UpdateResponse{State: stateForServer(t, sr, state)}
	r.Update(context.Background(), resource.UpdateRequest{State: stateForServer(t, sr, state), Plan: planForServer(t, sr, next)}, &resp)
	return resp
}

func stored(t *testing.T, s tfsdk.State) serverModel {
	t.Helper()
	var m serverModel
	if d := s.Get(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	return m
}

func TestPlanUpgradeInPlace(t *testing.T) {
	f := upgradeFake()
	r, sr, state := running(t, f, "")
	next := planned(state, "cvx-core-4")

	mp := modify(t, r, sr, state, next)
	if mp.Diagnostics.HasError() || len(mp.RequiresReplace) != 0 {
		t.Fatalf("an upgrade keeps the server: %v %v", mp.Diagnostics, mp.RequiresReplace)
	}
	var shown serverModel
	mp.Plan.Get(context.Background(), &shown)
	if !shown.IPv4.Equal(state.IPv4) {
		t.Fatalf("the address stays, got %v", shown.IPv4)
	}

	up := update(t, r, sr, state, next)
	if up.Diagnostics.HasError() {
		t.Fatal(up.Diagnostics)
	}
	got := stored(t, up.State)
	if got.Plan.ValueString() != "cvx-core-4" || got.PriceHourly.ValueString() != "0.02" || !got.ID.Equal(state.ID) {
		t.Fatalf("unexpected state %v %v", got.Plan, got.PriceHourly)
	}
	want := map[string]string{"plan": "cvx-core-4", "confirm": "web-1", "accepted_price_per_hour": "0.0200"}
	if len(f.planBodies) != 1 || f.orders != 1 {
		t.Fatalf("one upgrade and no new order, got %v, %d orders", f.planBodies, f.orders)
	}
	for k, v := range want {
		if f.planBodies[0][k] != v {
			t.Fatalf("%s = %q, want %q", k, f.planBodies[0][k], v)
		}
	}
}

func TestPlanChangeThatCannotBeInPlace(t *testing.T) {
	off := func(f *fakeCloud) { f.planOff = true }
	busy := func(f *fakeCloud) { f.planReason = "action_in_progress" }
	unsupported := func(f *fakeCloud) { f.planReason = "plan_change_unsupported" }
	none := func(*fakeCloud) {}
	for name, tc := range map[string]struct {
		setup   func(*fakeCloud)
		plan    string
		replace bool
	}{
		"smaller plan":                   {setup: none, plan: "cvx-core-1", replace: true},
		"smaller plan without the route": {setup: off, plan: "cvx-core-1", replace: true},
		"unsupported":                    {setup: unsupported, plan: "cvx-core-4", replace: true},
		"bigger plan without the route":  {setup: off, plan: "cvx-core-4"},
		"busy":                           {setup: busy, plan: "cvx-core-4"},
		"bigger plan not offered":        {setup: func(f *fakeCloud) { f.planOptions = nil }, plan: "cvx-core-4"},
		"unknown plan":                   {setup: none, plan: "no-such-plan"},
	} {
		t.Run(name, func(t *testing.T) {
			f := upgradeFake()
			r, sr, state := running(t, f, "")
			tc.setup(f)
			mp := modify(t, r, sr, state, planned(state, tc.plan))
			if (len(mp.RequiresReplace) > 0) != tc.replace {
				t.Fatalf("replace = %v, want %v (%v)", mp.RequiresReplace, tc.replace, mp.Diagnostics)
			}
			if tc.replace && mp.Diagnostics.WarningsCount() != 1 {
				t.Fatalf("a replacement is warned about: %v", mp.Diagnostics)
			}
			if mp.Diagnostics.HasError() == tc.replace {
				t.Fatalf("error expected only when nothing is replaced: %v", mp.Diagnostics)
			}
		})
	}
}

func TestNoReplacementThatCannotBeOrdered(t *testing.T) {
	for name, tc := range map[string]struct {
		setup  func(*fakeCloud)
		change func(*serverModel)
	}{
		"new name and an unknown plan": {setup: func(*fakeCloud) {}, change: func(m *serverModel) {
			m.Plan, m.Name = types.StringValue("no-such-plan"), types.StringValue("web-2")
		}},
		"smaller plan while the account is on hold": {setup: func(f *fakeCloud) { f.planReason = "account_on_hold" }, change: func(m *serverModel) {
			m.Plan = types.StringValue("cvx-core-1")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := upgradeFake()
			r, sr, state := running(t, f, "")
			tc.setup(f)
			next := planned(state, "cvx-core-4")
			tc.change(&next)
			mp := modify(t, r, sr, state, next)
			if !mp.Diagnostics.HasError() || len(mp.RequiresReplace) != 0 {
				t.Fatalf("nothing is destroyed: %v %v", mp.Diagnostics, mp.RequiresReplace)
			}
		})
	}
}

func TestPlanAlreadyUpgradedOrUpgrading(t *testing.T) {
	for name, setup := range map[string]func(*fakeCloud, string){
		"done": func(f *fakeCloud, id string) { f.servers[id].Plan = "cvx-core-4"; f.planOptions = nil },
		"in progress": func(f *fakeCloud, _ string) {
			f.change = &client.PlanChange{ID: "change-0", ToPlan: "cvx-core-4", Status: "in_progress"}
			f.planOptions = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := upgradeFake()
			r, sr, state := running(t, f, "")
			setup(f, state.ID.ValueString())
			next := planned(state, "cvx-core-4")
			if mp := modify(t, r, sr, state, next); mp.Diagnostics.HasError() || len(mp.RequiresReplace) != 0 {
				t.Fatalf("the server is kept: %v %v", mp.Diagnostics, mp.RequiresReplace)
			}
			up := update(t, r, sr, state, next)
			if up.Diagnostics.HasError() || len(f.planBodies) != 0 {
				t.Fatalf("no second upgrade is asked for: %v %v", up.Diagnostics, f.planBodies)
			}
			if got := stored(t, up.State); got.Plan.ValueString() != "cvx-core-4" {
				t.Fatalf("plan in state = %v", got.Plan)
			}
		})
	}
}

func TestPlanUpgradeIsKeptWhenPowerFails(t *testing.T) {
	f := upgradeFake()
	r, sr, state := running(t, f, "")
	f.failActions = true
	next := planned(state, "cvx-core-4")
	next.PowerState = types.StringValue("stopped")
	up := update(t, r, sr, state, next)
	if !up.Diagnostics.HasError() {
		t.Fatal("the power action failed")
	}
	if got := stored(t, up.State); got.Plan.ValueString() != "cvx-core-4" || got.PriceHourly.ValueString() != "0.02" {
		t.Fatalf("the upgrade stays in state, got %v %v", got.Plan, got.PriceHourly)
	}
}

func TestPlanUpgradeRespectsMaxHourlyPrice(t *testing.T) {
	f := upgradeFake()
	r, sr, state := running(t, f, "0.015")
	next := planned(state, "cvx-core-4")
	if mp := modify(t, r, sr, state, next); !mp.Diagnostics.HasError() {
		t.Fatal("the plan must fail above max_hourly_price")
	}
	if up := update(t, r, sr, state, next); !up.Diagnostics.HasError() || len(f.planBodies) != 0 {
		t.Fatalf("nothing is changed above max_hourly_price: %v", f.planBodies)
	}
}

func TestPlanUpgradeFailureKeepsOldPlan(t *testing.T) {
	f := upgradeFake()
	f.planFails = "failed"
	r, sr, state := running(t, f, "")
	up := update(t, r, sr, state, planned(state, "cvx-core-4"))
	if !up.Diagnostics.HasError() {
		t.Fatal("a failed upgrade is an error")
	}
	if got := stored(t, up.State); got.Plan.ValueString() != "cvx-core-2" {
		t.Fatalf("state keeps the old plan, got %v", got.Plan)
	}
}
