package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

// runKeepState plans the ipv4 attribute of a stored server against a planned one.
func runKeepState(t *testing.T, stored, planned serverModel, plannedIP types.String) types.String {
	t.Helper()
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	_, sr := newServerResource(t, f, "")
	planned.IPv4 = plannedIP
	req := planmodifier.StringRequest{
		Path: path.Root("ipv4"), State: stateForServer(t, sr, stored), Plan: planForServer(t, sr, planned),
		StateValue: stored.IPv4, PlanValue: plannedIP, ConfigValue: types.StringNull(),
	}
	resp := &planmodifier.StringResponse{PlanValue: plannedIP}
	keepStateModifier{}.PlanModifyString(context.Background(), req, resp)
	return resp.PlanValue
}

func TestKeepStateModifier(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	created := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	var stored serverModel
	created.State.Get(context.Background(), &stored)
	ip := stored.IPv4

	// Only power_state changes: the address stays.
	same := stored
	same.PowerState = types.StringValue("stopped")
	if got := runKeepState(t, stored, same, types.StringUnknown()); got.IsUnknown() || !got.Equal(ip) {
		t.Fatalf("a power change keeps the address, got %v want %v", got, ip)
	}
	// The server is replaced: the new address is unknown.
	moved := stored
	moved.Location = types.StringValue("NL")
	if got := runKeepState(t, stored, moved, types.StringUnknown()); !got.IsUnknown() {
		t.Fatalf("a replaced server has an unknown address, got %v", got)
	}
}

func stateForServer(t *testing.T, sr resource.SchemaResponse, m serverModel) tfsdk.State {
	t.Helper()
	s := tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
	if d := s.Set(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	return s
}

func TestKeepStateModifierSkipsEmptyStoredValue(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	created := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	var stored serverModel
	created.State.Get(context.Background(), &stored)
	stored.IPv4 = types.StringNull()
	same := stored
	same.PowerState = types.StringValue("stopped")
	if got := runKeepState(t, stored, same, types.StringUnknown()); !got.IsUnknown() {
		t.Fatalf("an empty stored value may still appear later, so it stays unknown, got %v", got)
	}
}
