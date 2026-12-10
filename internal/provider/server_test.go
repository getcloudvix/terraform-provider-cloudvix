package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

type fakeCloud struct {
	mu        sync.Mutex
	servers   map[string]*client.Server
	orders    int
	keysSeen  []string
	failNext  bool // next order ends as failed
	flaky     int  // number of 500s to answer on the first POST /servers
	statuses  []string
	deleted   []string
	confirmed []string
	actions   []string
	estimate  string
}

const catalogJSON = `{"locations":[{"code":"DE","country":"Germany","city":"Frankfurt","provisioning":{"typical_minutes":3,"slow_after_minutes":15,"measured":true}}],"images":[{"slug":"ubuntu-24.04","family":"ubuntu","version":"24.04","locations":["DE"]}],"plans":[{"code":"cvx-core-2","plan_name":"Core 2","plan_line":null,"family":"core","cpu":null,"vcpu":2,"ram_gb":4,"disk_gb":40,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"5","yearly":"50"},"availability":{"DE":"available"}}],"api_billing":["hourly","daily"]}`

func (f *fakeCloud) handler(t *testing.T) http.Handler {
	byKey := map[string]*client.Server{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("X-Request-Id", "req-9")
		write := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/catalog":
			_, _ = w.Write([]byte(catalogJSON))
		case r.URL.Path == "/price-estimate":
			p := f.estimate
			if p == "" {
				p = "0.01"
			}
			write(200, map[string]string{"price_per_hour": p, "price_per_day": "0.2"})
		case r.Method == "POST" && r.URL.Path == "/servers":
			key := r.Header.Get("Idempotency-Key")
			f.keysSeen = append(f.keysSeen, key)
			if f.flaky > 0 {
				f.flaky--
				write(500, map[string]any{"error": map[string]string{"code": "internal_error", "message": "boom"}})
				return
			}
			if s, ok := byKey[key]; ok {
				write(200, s)
				return
			}
			var b client.CreateServerRequest
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.orders++
			name := "cvx-test"
			if b.Name != nil {
				name = *b.Name
			}
			kid := b.SSHKeyID
			s := &client.Server{ID: "22222222-2222-4222-8222-222222222222", Name: name, Status: "pending", Location: b.Location, Image: b.Image, Plan: b.Plan, Billing: b.Billing, Access: "ssh_key", SSHKeyID: &kid, CreatedAt: "2026-12-10T10:00:00Z"}
			s.Price.Hourly, s.Price.Daily = "0.01", "0.2"
			f.servers[s.ID] = s
			byKey[key] = s
			write(201, s)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/servers/"):
			s, ok := f.servers[strings.TrimPrefix(r.URL.Path, "/servers/")]
			if !ok {
				write(404, map[string]any{"error": map[string]string{"code": "not_found", "message": "No such server."}})
				return
			}
			if len(f.statuses) > 0 {
				s.Status, f.statuses = f.statuses[0], f.statuses[1:]
				if s.Status == "running" {
					ip := "203.0.113.5"
					s.IPv4 = &ip
				}
				if s.Status == "failed" {
					fr := "unavailable"
					s.FailureReason = &fr
				}
			}
			write(200, s)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/actions"):
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.actions = append(f.actions, b["type"])
			for _, s := range f.servers {
				if b["type"] == "stop" {
					s.Status = "stopped"
				} else {
					s.Status = "running"
				}
			}
			write(200, map[string]any{"type": b["type"], "queued": true})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/servers/"):
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			id := strings.TrimPrefix(r.URL.Path, "/servers/")
			f.confirmed = append(f.confirmed, b["confirm"])
			f.deleted = append(f.deleted, id)
			delete(f.servers, id)
			write(200, map[string]any{"type": "delete", "queued": false})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	})
}

func newServerResource(t *testing.T, f *fakeCloud, maxPrice string) (*serverResource, resource.SchemaResponse) {
	pollWaitSeconds, pollPause = 0, time.Millisecond
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c, _ := client.New(srv.URL, "cvx_test", "t")
	if err := c.SetMaxHourlyPrice(maxPrice); err != nil {
		t.Fatal(err)
	}
	r := &serverResource{client: c}
	var sr resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	return r, sr
}

func srvPlan(loc, img, plan string) serverModel {
	return serverModel{ID: types.StringUnknown(), Name: types.StringValue("web-1"), Location: types.StringValue(loc), Image: types.StringValue(img), Plan: types.StringValue(plan),
		Billing: types.StringValue("hourly"), SSHKeyID: types.StringValue("11111111-1111-4111-8111-111111111111"), UserData: types.StringNull(),
		PowerState: types.StringUnknown(), CreateTimeout: types.Int64Value(1), Status: types.StringUnknown(), IPv4: types.StringUnknown(), IPv6: types.StringUnknown(),
		Hostname: types.StringUnknown(), HostnameState: types.StringUnknown(), PriceHourly: types.StringUnknown(), PriceDaily: types.StringUnknown(), CreatedAt: types.StringUnknown()}
}

func doCreate(t *testing.T, r *serverResource, sr resource.SchemaResponse, m serverModel) resource.CreateResponse {
	state := tfsdkEmptyState(sr)
	resp := resource.CreateResponse{State: state}
	r.Create(context.Background(), resource.CreateRequest{Plan: planForServer(t, sr, m)}, &resp)
	return resp
}

func TestServerCreateWaitsForRunning(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"provisioning", "provisioning", "running"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var st serverModel
	resp.State.Get(context.Background(), &st)
	if st.Status.ValueString() != "running" || st.IPv4.ValueString() != "203.0.113.5" || st.PowerState.ValueString() != "running" {
		t.Fatalf("bad state %+v", st)
	}
	if f.orders != 1 {
		t.Fatalf("expected one order, got %d", f.orders)
	}
}

func TestServerCreateRetryAfterErrorReusesIdempotencyKey(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, flaky: 1, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if len(f.keysSeen) != 2 || f.keysSeen[0] != f.keysSeen[1] || f.keysSeen[0] == "" || f.orders != 1 {
		t.Fatalf("a retry must reuse the key and order once: keys=%v orders=%d", f.keysSeen, f.orders)
	}
}

func TestServerCreateRefusedBeforeOrdering(t *testing.T) {
	cases := []struct {
		name, max, loc, img, plan, want string
	}{
		{"unknown location", "", "XX", "ubuntu-24.04", "cvx-core-2", "Valid locations: DE"},
		{"unknown image", "", "DE", "nope", "cvx-core-2", "Valid images: ubuntu-24.04"},
		{"unknown plan", "", "DE", "ubuntu-24.04", "nope", "Valid plans: cvx-core-2"},
		{"over max price", "0.005", "DE", "ubuntu-24.04", "cvx-core-2", "max_hourly_price"},
	}
	for _, c := range cases {
		f := &fakeCloud{servers: map[string]*client.Server{}}
		r, sr := newServerResource(t, f, c.max)
		resp := doCreate(t, r, sr, srvPlan(c.loc, c.img, c.plan))
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Summary()+resp.Diagnostics.Errors()[0].Detail(), c.want) {
			t.Errorf("%s: expected error containing %q, got %v", c.name, c.want, resp.Diagnostics)
		}
		if f.orders != 0 {
			t.Errorf("%s: nothing may be ordered", c.name)
		}
	}
	// at the limit is fine
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "0.01")
	if resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2")); resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
}

func TestServerFailedOrderIsCleanedUpAndLeavesNoState(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"provisioning", "failed"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "Nothing was charged") {
		t.Fatalf("expected a failed-order error, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("a failed server must not stay in state")
	}
	if len(f.deleted) != 1 {
		t.Fatal("the failed record should be removed from the list")
	}
}

func TestServerTimeoutKeepsServerInStateTainted(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"provisioning"}}
	r, sr := newServerResource(t, f, "")
	m := srvPlan("DE", "ubuntu-24.04", "cvx-core-2")
	m.CreateTimeout = types.Int64Value(1)
	// keep it provisioning forever
	f.statuses = nil
	for i := 0; i < 3000; i++ {
		f.statuses = append(f.statuses, "provisioning")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	resp := resource.CreateResponse{State: tfsdkEmptyState(sr)}
	r.Create(ctx, resource.CreateRequest{Plan: planForServer(t, sr, m)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error while the server never becomes ready")
	}
	if resp.State.Raw.IsNull() {
		t.Fatal("the ordered server must stay in state (tainted) so it is not lost or ordered twice")
	}
}

func TestServerReadGoneAndDeleteConfirmsName(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if dr.Diagnostics.HasError() {
		t.Fatal(dr.Diagnostics)
	}
	if len(f.confirmed) != 1 || f.confirmed[0] != "web-1" {
		t.Fatalf("delete must confirm with the exact name, got %v", f.confirmed)
	}
	rr := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &rr)
	if rr.Diagnostics.HasError() || !rr.State.Raw.IsNull() {
		t.Fatal("a server deleted outside Terraform must leave state without error:", rr.Diagnostics)
	}
}

func TestServerPowerStateIsChangedInPlace(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	var st serverModel
	resp.State.Get(context.Background(), &st)
	plan := st
	plan.PowerState = types.StringValue("stopped")
	ur := resource.UpdateResponse{State: resp.State}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planForServer(t, sr, plan), State: resp.State}, &ur)
	if ur.Diagnostics.HasError() {
		t.Fatal(ur.Diagnostics)
	}
	var out serverModel
	ur.State.Get(context.Background(), &out)
	if out.Status.ValueString() != "stopped" || out.PowerState.ValueString() != "stopped" || len(f.actions) != 1 || f.actions[0] != "stop" {
		t.Fatalf("unexpected %+v actions=%v", out, f.actions)
	}
}

func TestServerSchemaAndUserDataSensitive(t *testing.T) {
	var sr resource.SchemaResponse
	(&serverResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatal(d)
	}
	if !sr.Schema.Attributes["user_data"].IsSensitive() {
		t.Fatal("user_data must be sensitive")
	}
	if _, ok := sr.Schema.Attributes["root_password"]; ok {
		t.Fatal("no password attribute in v0.1")
	}
}
