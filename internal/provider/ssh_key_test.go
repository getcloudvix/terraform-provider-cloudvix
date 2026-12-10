package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

const pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEXAMPLEKEY laptop"

type fakeAPI struct {
	keys    map[string]client.SSHKey
	creates int
	inUse   bool
}

func (f *fakeAPI) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req-123")
		switch {
		case r.Method == "POST" && r.URL.Path == "/ssh-keys":
			var b struct{ Name, PublicKey string }
			var raw map[string]string
			_ = json.NewDecoder(r.Body).Decode(&raw)
			b.Name, b.PublicKey = raw["name"], raw["public_key"]
			for _, k := range f.keys {
				if k.Fingerprint == "fp-"+b.PublicKey {
					_ = json.NewEncoder(w).Encode(k)
					return
				}
			}
			f.creates++
			k := client.SSHKey{ID: "11111111-1111-4111-8111-111111111111", Name: b.Name, Type: "ssh-ed25519", Fingerprint: "fp-" + b.PublicKey, CreatedAt: "2026-12-10T10:00:00Z"}
			f.keys[k.ID] = k
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(k)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/ssh-keys/"):
			k, ok := f.keys[strings.TrimPrefix(r.URL.Path, "/ssh-keys/")]
			if !ok {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"No such key."}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(k)
		case r.Method == "GET" && r.URL.Path == "/ssh-keys":
			list := []client.SSHKey{}
			for _, k := range f.keys {
				list = append(list, k)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ssh_keys": list})
		case r.Method == "DELETE":
			if f.inUse {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error":{"code":"ssh_key_in_use","message":"A server uses it."}}`))
				return
			}
			delete(f.keys, strings.TrimPrefix(r.URL.Path, "/ssh-keys/"))
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
}

func newResource(t *testing.T, f *fakeAPI) (*sshKeyResource, resource.SchemaResponse) {
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c, _ := client.New(srv.URL, "cvx_test", "t")
	r := &sshKeyResource{client: c}
	var sr resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &sr)
	return r, sr
}

func planFor(t *testing.T, sr resource.SchemaResponse, m sshKeyModel) tfsdk.Plan {
	p := tfsdk.Plan{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	return p
}

func emptyState(sr resource.SchemaResponse) tfsdk.State {
	return tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
}

func create(t *testing.T, r *sshKeyResource, sr resource.SchemaResponse, name, key string) resource.CreateResponse {
	m := sshKeyModel{ID: types.StringUnknown(), Name: types.StringValue(name), PublicKey: types.StringValue(key), Type: types.StringUnknown(), Fingerprint: types.StringUnknown(), CreatedAt: types.StringUnknown()}
	resp := resource.CreateResponse{State: emptyState(sr)}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, sr, m)}, &resp)
	return resp
}

func TestSSHKeyCreateReadDelete(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	resp := create(t, r, sr, "laptop", pub)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var st sshKeyModel
	resp.State.Get(context.Background(), &st)
	if st.ID.ValueString() == "" || st.Fingerprint.ValueString() == "" || st.PublicKey.ValueString() != pub {
		t.Fatalf("bad state %+v", st)
	}
	// read keeps the configured key text
	rr := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &rr)
	if rr.Diagnostics.HasError() || rr.State.Raw.IsNull() {
		t.Fatalf("read failed: %v", rr.Diagnostics)
	}
	// deleted outside Terraform: removed from state, no error
	f.keys = map[string]client.SSHKey{}
	rr2 := resource.ReadResponse{State: resp.State}
	r.Read(context.Background(), resource.ReadRequest{State: resp.State}, &rr2)
	if rr2.Diagnostics.HasError() || !rr2.State.Raw.IsNull() {
		t.Fatalf("a missing key must leave state: %v", rr2.Diagnostics)
	}
}

func TestSSHKeyRefusesPrivateKey(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	resp := create(t, r, sr, "bad", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----")
	if !resp.Diagnostics.HasError() || f.creates != 0 {
		t.Fatal("a private key must be refused before any request")
	}
	if strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "abc") {
		t.Fatal("the key text must not be echoed")
	}
}

func TestSSHKeyExistingKeyWithOtherNameIsAnError(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	if resp := create(t, r, sr, "first", pub); resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	resp := create(t, r, sr, "second", pub)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "terraform import") {
		t.Fatalf("expected a hint to import, got %v", resp.Diagnostics)
	}
	if again := create(t, r, sr, "first", pub); again.Diagnostics.HasError() {
		t.Fatal("same name and key must adopt the stored key:", again.Diagnostics)
	}
}

func TestSSHKeyDeleteSurfacesInUseAndRequestID(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	resp := create(t, r, sr, "laptop", pub)
	f.inUse = true
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if !dr.Diagnostics.HasError() {
		t.Fatal("in-use key must be an error")
	}
	d := dr.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(d, "ssh_key_in_use") || !strings.Contains(d, "req-123") {
		t.Fatalf("error should carry code and request id: %s", d)
	}
	f.inUse = false
	dr = resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if dr.Diagnostics.HasError() || len(f.keys) != 0 {
		t.Fatal("delete should work", dr.Diagnostics)
	}
}

func TestSSHKeySchemaValid(t *testing.T) {
	var sr resource.SchemaResponse
	(&sshKeyResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(context.Background()); d.HasError() {
		t.Fatal(d)
	}
}

func TestReplaceWhenKeyChanges(t *testing.T) {
	run := func(state, plan types.String, stateNull bool) bool {
		raw := tftypes.NewValue(tftypes.String, "x")
		if stateNull {
			raw = tftypes.NewValue(tftypes.Object{}, nil)
		}
		req := planmodifier.StringRequest{StateValue: state, PlanValue: plan, State: tfsdk.State{Raw: raw}}
		var resp planmodifier.StringResponse
		replaceWhenKeyChanges{}.PlanModifyString(context.Background(), req, &resp)
		return resp.RequiresReplace
	}
	if run(types.StringNull(), types.StringValue(pub), false) {
		t.Error("after import (no key in state) the first apply must not replace")
	}
	if run(types.StringValue(pub), types.StringValue(pub+"\n"), false) {
		t.Error("only whitespace changed: no replace")
	}
	if !run(types.StringValue(pub), types.StringValue("ssh-ed25519 OTHER x"), false) {
		t.Error("a different key must replace")
	}
}
