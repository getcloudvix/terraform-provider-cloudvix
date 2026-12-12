package provider

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"golang.org/x/crypto/ssh"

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
	for _, e := range resp.Diagnostics.Errors() {
		if strings.Contains(e.Detail()+e.Summary(), "OPENSSH") || strings.Contains(e.Detail(), "abc") {
			t.Fatal("the key text must not be echoed")
		}
	}
	if !resp.State.Raw.IsNull() {
		t.Fatal("nothing must be stored")
	}
}

func TestSSHKeyExistingKeyWithOtherNameIsAnError(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	if resp := create(t, r, sr, "first", pub); resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	resp := create(t, r, sr, "second", pub)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), `data "cloudvix_ssh_key"`) {
		t.Fatalf("expected a hint to use the data source, got %v", resp.Diagnostics)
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

func TestPublicKeyValidator(t *testing.T) {
	bad := []string{"", "  ", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc", "PuTTY-User-Key-File-3: ssh-ed25519", "-----begin rsa private key-----", pub + "\nssh-rsa AAAA more", "not a key"}
	for _, k := range bad {
		var resp validator.StringResponse
		publicKeyValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(k)}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("%q must be refused at validate time", k)
		}
		for _, e := range resp.Diagnostics.Errors() {
			if strings.Contains(e.Detail(), "abc") {
				t.Error("value echoed")
			}
		}
	}
	for _, k := range []string{pub, pub + "\n", "ssh-rsa AAAAB3 me@host"} {
		var resp validator.StringResponse
		publicKeyValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(k)}, &resp)
		if resp.Diagnostics.HasError() {
			t.Errorf("%q must be accepted", k)
		}
	}
	var unknown validator.StringResponse
	publicKeyValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringUnknown()}, &unknown)
	if unknown.Diagnostics.HasError() {
		t.Error("unknown values are validated later")
	}
}

func realKey(t *testing.T) (line, fp string) {
	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ssh.NewPublicKey(pubKey)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sk))), ssh.FingerprintSHA256(sk)
}

func TestSSHKeyUpdateAfterImportChecksFingerprint(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	lineA, fpA := realKey(t)
	lineB, _ := realKey(t)
	// state as after import: id, name, type, fingerprint, created_at; no public_key
	st := emptyState(sr)
	st.Set(context.Background(), &sshKeyModel{ID: types.StringValue("id1"), Name: types.StringValue("laptop"), PublicKey: types.StringNull(),
		Type: types.StringValue("ssh-ed25519"), Fingerprint: types.StringValue(fpA), CreatedAt: types.StringValue("2026-12-10T10:00:00Z")})
	mk := func(line string) tfsdk.Plan {
		return planFor(t, sr, sshKeyModel{ID: types.StringValue("id1"), Name: types.StringValue("laptop"), PublicKey: types.StringValue(line),
			Type: types.StringValue("ssh-ed25519"), Fingerprint: types.StringValue(fpA), CreatedAt: types.StringValue("2026-12-10T10:00:00Z")})
	}
	bad := resource.UpdateResponse{State: st}
	r.Update(context.Background(), resource.UpdateRequest{Plan: mk(lineB), State: st}, &bad)
	if !bad.Diagnostics.HasError() {
		t.Fatal("a different key than the imported one must be an error")
	}
	good := resource.UpdateResponse{State: st}
	r.Update(context.Background(), resource.UpdateRequest{Plan: mk(lineA + "\n"), State: st}, &good)
	if good.Diagnostics.HasError() {
		t.Fatal(good.Diagnostics)
	}
	var out sshKeyModel
	good.State.Get(context.Background(), &out)
	if out.PublicKey.ValueString() != lineA+"\n" {
		t.Fatal("configured key must be recorded")
	}
}

func TestSSHKeyDeleteMissingKeyIsFine(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{}}
	r, sr := newResource(t, f)
	resp := create(t, r, sr, "laptop", pub)
	f.keys = map[string]client.SSHKey{}
	dr := resource.DeleteResponse{}
	r.Delete(context.Background(), resource.DeleteRequest{State: resp.State}, &dr)
	if dr.Diagnostics.HasError() {
		t.Fatal(dr.Diagnostics)
	}
}

func TestSSHKeyDataSourceLookups(t *testing.T) {
	f := &fakeAPI{keys: map[string]client.SSHKey{
		"a": {ID: "a", Name: "one", Type: "ssh-ed25519", Fingerprint: "fa", CreatedAt: "t"},
		"b": {ID: "b", Name: "dup", Type: "ssh-ed25519", Fingerprint: "fb", CreatedAt: "t"},
		"c": {ID: "c", Name: "dup", Type: "ssh-ed25519", Fingerprint: "fc", CreatedAt: "t"},
	}}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	c, _ := client.New(srv.URL, "k", "t")
	d := &sshKeyDS{client: c}
	var sr datasource.SchemaResponse
	d.Schema(context.Background(), datasource.SchemaRequest{}, &sr)
	read := func(id, name types.String) datasource.ReadResponse {
		cfg := tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
		st := tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
		tmp := tfsdk.State{Schema: sr.Schema, Raw: cfg.Raw}
		tmp.Set(context.Background(), &sshKeyDSModel{ID: id, Name: name, Type: types.StringNull(), Fingerprint: types.StringNull(), CreatedAt: types.StringNull()})
		cfg.Raw = tmp.Raw
		resp := datasource.ReadResponse{State: st}
		d.Read(context.Background(), datasource.ReadRequest{Config: cfg}, &resp)
		return resp
	}
	if r := read(types.StringNull(), types.StringValue("one")); r.Diagnostics.HasError() {
		t.Fatal("by name:", r.Diagnostics)
	}
	if r := read(types.StringValue("a"), types.StringNull()); r.Diagnostics.HasError() {
		t.Fatal("by id:", r.Diagnostics)
	}
	if r := read(types.StringNull(), types.StringValue("none")); !r.Diagnostics.HasError() {
		t.Fatal("no match must be an error")
	}
	if r := read(types.StringNull(), types.StringValue("dup")); !r.Diagnostics.HasError() || !strings.Contains(r.Diagnostics.Errors()[0].Summary(), "More than one") {
		t.Fatal("two matches must be an error")
	}
	if r := read(types.StringValue("zzz"), types.StringNull()); !r.Diagnostics.HasError() {
		t.Fatal("unknown id must be an error")
	}
}

func tfsdkEmptyState(sr resource.SchemaResponse) tfsdk.State { return emptyState(sr) }

func planForServer(t *testing.T, sr resource.SchemaResponse, m serverModel) tfsdk.Plan {
	p := tfsdk.Plan{Schema: sr.Schema, Raw: tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil)}
	if d := p.Set(context.Background(), &m); d.HasError() {
		t.Fatal(d)
	}
	return p
}
