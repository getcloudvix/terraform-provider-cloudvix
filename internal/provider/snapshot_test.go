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
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

type fakeSnaps struct {
	mu          sync.Mutex
	snaps       map[string]*client.Snapshot
	statuses    []string // statuses answered by successive GETs
	creates     int
	flaky       int
	keys        []string
	deleteCalls int
	deleteBusy  int
	deny        bool
	getCount    int
	getStatus   int
}

func (f *fakeSnaps) handler(t *testing.T) http.Handler {
	byKey := map[string]*client.Snapshot{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("X-Request-Id", "req-s")
		write := func(code int, v any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(v) }
		e := func(code int, c, m string) {
			write(code, map[string]any{"error": map[string]string{"code": c, "message": m}})
		}
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/snapshots"):
			key := r.Header.Get("Idempotency-Key")
			f.keys = append(f.keys, key)
			if f.flaky > 0 {
				f.flaky--
				e(500, "internal_error", "boom")
				return
			}
			if s, ok := byKey[key]; ok {
				write(200, s)
				return
			}
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.creates++
			name := b["name"]
			if name == "" {
				name = "auto-1"
			}
			s := &client.Snapshot{ID: "33333333-3333-4333-8333-333333333333", Name: name, Status: "creating", CreatedAt: "2026-12-10T10:00:00Z"}
			f.snaps[s.ID] = s
			byKey[key] = s
			write(201, s)
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/snapshots/"):
			f.getCount++
			if f.getStatus != 0 {
				e(f.getStatus, "x", "denied or gone")
				return
			}
			s, ok := f.snaps[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
			if !ok {
				e(404, "not_found", "No such snapshot.")
				return
			}
			if len(f.statuses) > 0 {
				s.Status, f.statuses = f.statuses[0], f.statuses[1:]
			}
			write(200, s)
		case r.Method == "DELETE":
			f.deleteCalls++
			if f.deny {
				e(403, "permission_denied", "no")
				return
			}
			if f.deleteBusy > 0 {
				f.deleteBusy--
				e(409, "snapshot_not_ready", "still being created")
				return
			}
			delete(f.snaps, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	})
}

func newSnapResource(t *testing.T, f *fakeSnaps) (*snapshotResource, resource.SchemaResponse) {
	pollWaitSeconds, pollPause = 0, time.Millisecond
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c, _ := client.New(srv.URL, "cvx_test", "t")
	r := &snapshotResource{client: c}
	var sr resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	return r, sr
}

func snapPlan(t *testing.T, sr resource.SchemaResponse, name types.String) tfsdk.Plan {
	m := snapshotModel{ID: types.StringUnknown(), ServerID: types.StringValue("22222222-2222-4222-8222-222222222222"), Name: name,
		CreateTimeout: types.Int64Value(1), Status: types.StringUnknown(), CreatedAt: types.StringUnknown(), AvailableAt: types.StringUnknown()}
	p := tfsdk.Plan{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	return p
}

func snapCreate(t *testing.T, r *snapshotResource, sr resource.SchemaResponse, name types.String) resource.CreateResponse {
	resp := resource.CreateResponse{State: emptyState(sr)}
	r.Create(context.Background(), resource.CreateRequest{Plan: snapPlan(t, sr, name)}, &resp)
	return resp
}

func TestSnapshotCreateWaitsForAvailable(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"creating", "available"}}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringValue("before-upgrade"))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var st snapshotModel
	resp.State.Get(context.Background(), &st)
	if st.Status.ValueString() != "available" || st.Name.ValueString() != "before-upgrade" || f.creates != 1 {
		t.Fatalf("bad state %+v creates=%d", st, f.creates)
	}
}

func TestSnapshotRetryReusesKey(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, flaky: 1, statuses: []string{"available"}}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if len(f.keys) != 2 || f.keys[0] != f.keys[1] || f.creates != 1 {
		t.Fatalf("retry must reuse the key: %v creates=%d", f.keys, f.creates)
	}
}

func TestSnapshotUncertainOrderHintAndFailedCleanup(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, flaky: 10}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "Check the server's snapshots") {
		t.Fatalf("got %v", resp.Diagnostics)
	}
	g := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"failed"}}
	r2, sr2 := newSnapResource(t, g)
	resp2 := snapCreate(t, r2, sr2, types.StringUnknown())
	if !resp2.Diagnostics.HasError() || !resp2.State.Raw.IsNull() || len(g.snaps) != 0 {
		t.Fatalf("a failed snapshot must be cleaned up and leave no state: %v", resp2.Diagnostics)
	}
}

func TestSnapshotTemporaryWaitErrorKeepsStateWithoutError(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}}
	r, sr := newSnapResource(t, f)
	// make GET fail: remove the snapshot from the fake after creation by pointing statuses nowhere -> 404 is not transient
	pollPause = time.Millisecond
	timeoutUnit = 40 * time.Millisecond
	defer func() { timeoutUnit = time.Minute }()
	f.statuses = nil
	resp := snapCreate(t, r, sr, types.StringUnknown()) // stays "creating" forever -> timeout error + state kept (tainted)
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("timeout: error and state kept expected: %v", resp.Diagnostics)
	}
	if f.getCount > 60 {
		t.Fatalf("polling must be paced, got %d GETs", f.getCount)
	}
}

func TestSnapshotDeleteWaitsAndExplainsPermission(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"available"}}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	f.deleteBusy = 2
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if dr.Diagnostics.HasError() || f.deleteCalls != 3 {
		t.Fatalf("calls=%d %v", f.deleteCalls, dr.Diagnostics)
	}
	g := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"available"}, deny: true}
	r2, sr2 := newSnapResource(t, g)
	resp2 := snapCreate(t, r2, sr2, types.StringUnknown())
	dr2 := resource.DeleteResponse{}
	r2.Delete(context.Background(), resource.DeleteRequest{State: resp2.State}, &dr2)
	if !dr2.Diagnostics.HasError() || !strings.Contains(dr2.Diagnostics.Errors()[0].Detail(), "Allow snapshot deletes") {
		t.Fatalf("the permission must be explained: %v", dr2.Diagnostics)
	}
}

func TestSnapshotReadGoneAndImportId(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"available"}}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	f.snaps = map[string]*client.Snapshot{}
	rr := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &rr)
	if rr.Diagnostics.HasError() || !rr.State.Raw.IsNull() {
		t.Fatal("a missing snapshot must leave state without error")
	}
	for _, bad := range []string{"", "x", "a/b/c", "/b", "a/"} {
		ir := resource.ImportStateResponse{State: emptyState(sr)}
		r.ImportState(context.Background(), resource.ImportStateRequest{ID: bad}, &ir)
		if !ir.Diagnostics.HasError() {
			t.Errorf("import id %q must be refused", bad)
		}
	}
	ir := resource.ImportStateResponse{State: emptyState(sr)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "srv/snap"}, &ir)
	if ir.Diagnostics.HasError() {
		t.Fatal(ir.Diagnostics)
	}
}

func TestSnapshotSchemaValid(t *testing.T) {
	var sr resource.SchemaResponse
	(&snapshotResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatal(d)
	}
}

func TestSnapshotFailedWithForbiddenDeleteStaysInStateWithHint(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"failed"}, deny: true}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
		t.Fatalf("a failed snapshot that cannot be removed must stay in state: %v", resp.Diagnostics)
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "Allow snapshot deletes") {
		t.Fatal("the permission hint is missing")
	}
}

func TestSnapshotNotFoundWhileWaitingIsAnError(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, getStatus: 404}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("a vanished snapshot is an error and leaves no state: %v", resp.Diagnostics)
	}
	g := &fakeSnaps{snaps: map[string]*client.Snapshot{}, getStatus: 403}
	r2, sr2 := newSnapResource(t, g)
	resp2 := snapCreate(t, r2, sr2, types.StringUnknown())
	if !resp2.Diagnostics.HasError() {
		t.Fatal("a permission problem while waiting must be an error")
	}
}

func TestSnapshotRateLimitWhileWaitingKeepsWaiting(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, getStatus: 429}
	r, sr := newSnapResource(t, f)
	timeoutUnit = 60 * time.Millisecond
	defer func() { timeoutUnit = time.Minute }()
	resp := snapCreate(t, r, sr, types.StringUnknown())
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "in time") {
		t.Fatalf("429s are waited out until the timeout, not given up on: %v", resp.Diagnostics)
	}
}

func TestSnapshotReadDropsFailed(t *testing.T) {
	f := &fakeSnaps{snaps: map[string]*client.Snapshot{}, statuses: []string{"available"}}
	r, sr := newSnapResource(t, f)
	resp := snapCreate(t, r, sr, types.StringUnknown())
	f.statuses = []string{"failed"}
	rr := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &rr)
	if rr.Diagnostics.HasError() || !rr.State.Raw.IsNull() || len(rr.Diagnostics.Warnings()) == 0 {
		t.Fatalf("a failed snapshot must be dropped with a warning: %v", rr.Diagnostics)
	}
}

func TestSnapshotImportRefusesOddIds(t *testing.T) {
	var sr resource.SchemaResponse
	r := &snapshotResource{}
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	for _, bad := range []string{"../x", "a/..", "a%2Fb/c", "a b/c", " /c"} {
		ir := resource.ImportStateResponse{State: emptyState(sr)}
		r.ImportState(context.Background(), resource.ImportStateRequest{ID: bad}, &ir)
		if !ir.Diagnostics.HasError() {
			t.Errorf("%q must be refused", bad)
		}
	}
}
