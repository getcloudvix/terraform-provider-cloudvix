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
	flaky     int
	statuses  []string
	deleted   []string
	confirmed []string
	actions   []string
	estimate  string

	promoRefusal   string
	orderBodies    []client.CreateServerRequest
	estimatePromos []string

	getErrors     int
	getFailAll    bool
	postPrice     string
	deleteInvalid int
	deleteBusy    int
	actionBusy    int
	deleteFails   bool
	getCount      int
	deleteCalls   int
	failActions   bool

	planOff     bool
	planReason  string
	planOptions []client.PlanOption
	planFails   string
	planBodies  []map[string]string
	change      *client.PlanChange
}

const catalogJSON = `{"locations":[{"code":"DE","country":"Germany","city":"Frankfurt","provisioning":{"typical_minutes":3,"slow_after_minutes":15,"measured":true}}],"images":[{"slug":"ubuntu-24.04","family":"ubuntu","version":"24.04","locations":["DE"]}],"plans":[{"code":"cvx-core-2","plan_name":"Core 2","plan_line":null,"family":"core","cpu":null,"vcpu":2,"ram_gb":4,"disk_gb":40,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"5","yearly":"50"},"availability":{"DE":"available"}},{"code":"cvx-core-1","plan_name":"cvx-core-1","family":"core","vcpu":1,"ram_gb":2,"disk_gb":20,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"3","yearly":"50"},"availability":{"DE":"available"}},{"code":"cvx-core-4","plan_name":"cvx-core-4","family":"core","vcpu":4,"ram_gb":8,"disk_gb":80,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"10","yearly":"50"},"availability":{"DE":"available"}}],"api_billing":["hourly","daily"]}`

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
			if code := r.URL.Query().Get("promo_code"); code != "" {
				f.estimatePromos = append(f.estimatePromos, code)
				if f.promoRefusal != "" {
					write(400, map[string]any{"error": map[string]string{"code": f.promoRefusal, "message": "Retry without `promo_code`."}})
					return
				}
			}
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
			f.orderBodies = append(f.orderBodies, b)
			if b.PromoCode != nil && f.promoRefusal != "" {
				write(400, map[string]any{"error": map[string]string{"code": f.promoRefusal, "message": "Retry without `promo_code`."}})
				return
			}
			f.orders++
			name := "cvx-test"
			if b.Name != nil {
				name = *b.Name
			}
			kid := b.SSHKeyID
			s := &client.Server{ID: "22222222-2222-4222-8222-222222222222", Name: name, Status: "pending", Location: b.Location, Image: b.Image, Plan: b.Plan, Billing: b.Billing, Access: "ssh_key", SSHKeyID: &kid, CreatedAt: "2026-12-10T10:00:00Z"}
			s.Price.Hourly, s.Price.Daily = "0.01", "0.2"
			if f.postPrice != "" {
				s.Price.Hourly = f.postPrice
			}
			f.servers[s.ID] = s
			byKey[key] = s
			write(201, s)
		case strings.HasSuffix(r.URL.Path, "/plan"):
			if f.planOff {
				write(404, map[string]any{"error": map[string]string{"code": "not_found", "message": "Not found."}})
				return
			}
			s := f.servers[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/servers/"), "/plan")]
			if r.Method == "POST" {
				var b map[string]string
				_ = json.NewDecoder(r.Body).Decode(&b)
				f.planBodies = append(f.planBodies, b)
				f.change = &client.PlanChange{ID: "change-1", ToPlan: b["plan"], Status: "in_progress"}
				write(200, map[string]any{"change": f.change})
				return
			}
			info := client.PlanInfo{Plan: s.Plan, Options: f.planOptions, Change: f.change}
			if f.planReason != "" {
				info.UnavailableReason = &f.planReason
				info.Options = []client.PlanOption{}
			}
			if f.change != nil && f.change.Status == "in_progress" {
				done := *f.change
				if f.planFails != "" {
					done.Status, done.Error = "failed", &f.planFails
				} else {
					done.Status = "done"
					s.Plan, s.Price.Hourly, s.Price.Daily = done.ToPlan, "0.02", "0.4"
				}
				info.Change = f.change
				f.change = &done
			}
			write(200, info)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/servers/"):
			f.getCount++
			if f.getErrors > 0 {
				f.getErrors--
				w.Header().Set("Retry-After", "0")
				write(429, map[string]any{"error": map[string]string{"code": "rate_limited", "message": "slow"}})
				return
			}
			if f.getFailAll {
				write(500, map[string]any{"error": map[string]string{"code": "internal_error", "message": "boom"}})
				return
			}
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
			if f.failActions {
				write(500, map[string]any{"error": map[string]string{"code": "internal_error", "message": "boom"}})
				return
			}
			if f.actionBusy > 0 {
				f.actionBusy--
				write(409, map[string]any{"error": map[string]string{"code": "action_in_progress", "message": "The server is still changing state."}})
				return
			}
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
			f.deleteCalls++
			if f.deleteFails {
				write(500, map[string]any{"error": map[string]string{"code": "internal_error", "message": "boom"}})
				return
			}
			if f.deleteBusy > 0 {
				f.deleteBusy--
				write(409, map[string]any{"error": map[string]string{"code": "action_in_progress", "message": "The server is still changing state."}})
				return
			}
			if f.deleteInvalid > 0 {
				f.deleteInvalid--
				write(409, map[string]any{"error": map[string]string{"code": "invalid_state", "message": "still being created"}})
				return
			}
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

func init() { client.RetryBackoffBase = time.Millisecond }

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
		Billing: types.StringValue("hourly"), SSHKeyID: types.StringValue("11111111-1111-4111-8111-111111111111"), UserData: types.StringNull(), PromoCode: types.StringNull(),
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

	f.statuses = nil
	for i := 0; i < 3000; i++ {
		f.statuses = append(f.statuses, "provisioning")
	}
	timeoutUnit = 50 * time.Millisecond
	defer func() { timeoutUnit = time.Minute }()
	resp := resource.CreateResponse{State: tfsdkEmptyState(sr)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planForServer(t, sr, m)}, &resp)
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

func TestServerTemporaryWaitErrorsDoNotTaint(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}, getErrors: 2}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if resp.Diagnostics.HasError() {
		t.Fatal("rate limits while waiting must be ridden out:", resp.Diagnostics)
	}

	g := &fakeCloud{servers: map[string]*client.Server{}, getFailAll: true}
	r2, sr2 := newServerResource(t, g, "")
	resp2 := doCreate(t, r2, sr2, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if resp2.Diagnostics.HasError() || resp2.State.Raw.IsNull() {
		t.Fatalf("a wait failure must keep the server in state without an error: %v", resp2.Diagnostics)
	}
	if len(resp2.Diagnostics.Warnings()) == 0 {
		t.Fatal("expected a warning")
	}
}

func TestServerPollingIsPaced(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}}
	for i := 0; i < 1000; i++ {
		f.statuses = append(f.statuses, "provisioning")
	}
	r, sr := newServerResource(t, f, "")
	pollPause = 20 * time.Millisecond
	timeoutUnit = 300 * time.Millisecond
	defer func() { pollPause, timeoutUnit = time.Millisecond, time.Minute }()
	doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	f.mu.Lock()
	n := f.getCount
	f.mu.Unlock()
	if n > 25 {
		t.Fatalf("polling must be paced: %d GETs in 300 ms", n)
	}
}

func TestServerOrderErrorHintAndPostOrderPriceCheck(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, flaky: 10}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "Check your servers list") {
		t.Fatalf("an uncertain order must tell the user to check: %v", resp.Diagnostics)
	}
	g := &fakeCloud{servers: map[string]*client.Server{}, postPrice: "0.09", statuses: []string{"running"}}
	r2, sr2 := newServerResource(t, g, "0.05")
	resp2 := doCreate(t, r2, sr2, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if !resp2.Diagnostics.HasError() || len(g.deleted) != 1 || !resp2.State.Raw.IsNull() {
		t.Fatalf("a dearer order must be undone: %v deleted=%v", resp2.Diagnostics, g.deleted)
	}
}

func TestServerFailedCleanupErrorIsReported(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"failed"}, deleteFails: true}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "delete it manually") {
		t.Fatalf("got %v", resp.Diagnostics)
	}
}

func TestServerDeleteWaitsWhileBeingCreatedWithoutHammering(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	f.deleteInvalid = 3
	pollPause = 10 * time.Millisecond
	defer func() { pollPause = time.Millisecond }()
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if dr.Diagnostics.HasError() || f.deleteCalls != 4 {
		t.Fatalf("expected 4 delete calls and success: calls=%d %v", f.deleteCalls, dr.Diagnostics)
	}

	g := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}, deleteInvalid: 1 << 30}
	r2, sr2 := newServerResource(t, g, "")
	resp2 := doCreate(t, r2, sr2, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	deleteTimeout = 100 * time.Millisecond
	pollPause = 10 * time.Millisecond
	defer func() { deleteTimeout = 5 * time.Minute }()
	dr2 := resource.DeleteResponse{}
	r2.Delete(context.Background(), resource.DeleteRequest{State: resp2.State}, &dr2)
	if !dr2.Diagnostics.HasError() || g.deleteCalls > 15 {
		t.Fatalf("must give up with an error, calls=%d %v", g.deleteCalls, dr2.Diagnostics)
	}
}

func TestServerCreateStateMatchesPlannedPowerState(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	m := srvPlan("DE", "ubuntu-24.04", "cvx-core-2")
	m.PowerState = types.StringValue("stopped")
	f.failActions = true
	resp := doCreate(t, r, sr, m)
	var st serverModel
	resp.State.Get(context.Background(), &st)
	if st.PowerState.ValueString() != "stopped" || st.ID.IsNull() {
		t.Fatalf("state must equal the plan for power_state and keep the server: %+v diags=%v", st, resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() || len(resp.Diagnostics.Warnings()) == 0 {
		t.Fatalf("a failed stop is a warning: %v", resp.Diagnostics)
	}
}

func TestServerPriceRollbackWaitsForInvalidState(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, postPrice: "0.09", deleteInvalid: 3}
	r, sr := newServerResource(t, f, "0.05")
	pollPause = 5 * time.Millisecond
	defer func() { pollPause = time.Millisecond }()
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	if !resp.Diagnostics.HasError() || len(f.deleted) != 1 || f.deleteCalls != 4 {
		t.Fatalf("rollback must retry until the server can be deleted: calls=%d deleted=%v", f.deleteCalls, f.deleted)
	}
}

func TestServerStopFailureAfterCreateKeepsServer(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}}
	r, sr := newServerResource(t, f, "")
	m := srvPlan("DE", "ubuntu-24.04", "cvx-core-2")
	m.PowerState = types.StringValue("stopped")
	f.statuses = []string{"running"}
	resp := doCreate(t, r, sr, m)
	if resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatal(resp.Diagnostics)
	}
}

func TestServerBusyAnswersAreWaitedOut(t *testing.T) {
	f := &fakeCloud{servers: map[string]*client.Server{}, statuses: []string{"running"}, actionBusy: 2, deleteBusy: 2}
	r, sr := newServerResource(t, f, "")
	resp := doCreate(t, r, sr, srvPlan("DE", "ubuntu-24.04", "cvx-core-2"))
	var st serverModel
	resp.State.Get(context.Background(), &st)
	plan := st
	plan.PowerState = types.StringValue("stopped")
	ur := resource.UpdateResponse{State: resp.State}
	r.Update(context.Background(), resource.UpdateRequest{Plan: planForServer(t, sr, plan), State: resp.State}, &ur)
	if ur.Diagnostics.HasError() || len(f.actions) != 1 || f.actions[0] != "stop" {
		t.Fatalf("a busy power action must be retried: %v actions=%v", ur.Diagnostics, f.actions)
	}
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: ur.State}, &dr)
	if dr.Diagnostics.HasError() || len(f.deleted) != 1 {
		t.Fatalf("a busy delete must be retried: %v deleted=%v", dr.Diagnostics, f.deleted)
	}
}
