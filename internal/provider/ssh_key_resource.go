package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

var (
	_ resource.Resource                = &sshKeyResource{}
	_ resource.ResourceWithImportState = &sshKeyResource{}
)

func NewSSHKeyResource() resource.Resource { return &sshKeyResource{} }

type sshKeyResource struct{ client *client.Client }

type sshKeyModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	PublicKey   types.String `tfsdk:"public_key"`
	Type        types.String `tfsdk:"type"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (r *sshKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (r *sshKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A public SSH key of your Cloudvix account. Use its `id` as `ssh_key_id` when ordering a server. Needs an API key with the `ssh_keys:write` right (and `read`). Changing the name or the key replaces the resource. Removing a key does not remove it from servers that already have it. If a key with the same name and content is already in your account, it is adopted, and destroying this resource then removes it (a key a server is still being created with is refused).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "Key id.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Required: true, Description: "Your name for the key.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"public_key": schema.StringAttribute{Required: true,
				Description:   "The public key line, e.g. `file(\"~/.ssh/id_ed25519.pub\")`. A private key is refused before anything is sent. After `terraform import` it is filled from your configuration on the next apply.",
				Validators:    []validator.String{publicKeyValidator{}},
				PlanModifiers: []planmodifier.String{replaceWhenKeyChanges{}}},
			"type":        schema.StringAttribute{Computed: true, Description: "Key type, e.g. `ssh-ed25519`.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"fingerprint": schema.StringAttribute{Computed: true, Description: "SHA-256 fingerprint, as `ssh-keygen -lf` shows it.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"created_at":  schema.StringAttribute{Computed: true, Description: "When the key was added (UTC).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
	}
}

// replaceWhenKeyChanges replaces the resource when the key text changes, but not when state has no key yet
// (after import the API never returns the key text, so the first apply just records the configured one).
type replaceWhenKeyChanges struct{}

func (replaceWhenKeyChanges) Description(context.Context) string {
	return "Replaces the resource when the public key changes."
}
func (m replaceWhenKeyChanges) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (replaceWhenKeyChanges) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if normalizeKey(req.StateValue.ValueString()) != normalizeKey(req.PlanValue.ValueString()) {
		resp.RequiresReplace = true
	}
}

func normalizeKey(s string) string { return strings.Join(strings.Fields(s), " ") }

var keyPrefixes = []string{"ssh-ed25519 ", "ssh-rsa ", "ecdsa-sha2-nistp256 ", "ecdsa-sha2-nistp384 ", "ecdsa-sha2-nistp521 ", "sk-ssh-ed25519@openssh.com ", "sk-ecdsa-sha2-nistp256@openssh.com "}

// checkPublicKey refuses obvious mistakes before anything is sent (and, as a validator, before `plan`
// prints the value). It never repeats the value in its message.
func checkPublicKey(k string) string {
	t := strings.TrimSpace(k)
	if t == "" {
		return "the public key is empty."
	}
	for _, pre := range keyPrefixes {
		if strings.HasPrefix(t, pre) && !strings.ContainsAny(t, "\r\n") {
			return ""
		}
	}
	return "this is not a single public key line (ssh-ed25519, ssh-rsa, ecdsa-sha2-...). If it is a private key, never put it in Terraform: use the matching .pub file."
}

type publicKeyValidator struct{}

func (publicKeyValidator) Description(context.Context) string { return "Must be one public key line." }
func (v publicKeyValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (publicKeyValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if msg := checkPublicKey(req.ConfigValue.ValueString()); msg != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid public key", msg)
	}
}

// fingerprintOf is the SHA-256 fingerprint of a public key line, as ssh-keygen -lf shows it.
func fingerprintOf(line string) (string, error) {
	pk, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return "", err
	}
	return ssh.FingerprintSHA256(pk), nil
}

func (r *sshKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return
	}
	r.client = c
}

func (r *sshKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client == nil {
		resp.Diagnostics.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return
	}
	if msg := checkPublicKey(plan.PublicKey.ValueString()); msg != "" {
		resp.Diagnostics.AddAttributeError(path.Root("public_key"), "Invalid public key", msg)
		return
	}
	key, created, err := r.client.CreateSSHKey(ctx, plan.Name.ValueString(), strings.TrimSpace(plan.PublicKey.ValueString()))
	if err != nil {
		resp.Diagnostics.AddError("Could not add the SSH key", err.Error())
		return
	}
	if !created && key.Name != plan.Name.ValueString() {
		resp.Diagnostics.AddError("This SSH key is already in your account",
			fmt.Sprintf("The same key is already in your account as %q (id %s). To use it for servers without managing it here, read it with `data \"cloudvix_ssh_key\" \"existing\" { name = %q }` and pass `data.cloudvix_ssh_key.existing.id` as `ssh_key_id`. Or give this resource the same name (it then adopts the key). Avoid `terraform import` unless Terraform should own the key: `terraform destroy` would delete it.", key.Name, key.ID, key.Name))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, sshKeyFromAPI(key, plan.PublicKey))...)
}

func sshKeyFromAPI(k *client.SSHKey, pub types.String) *sshKeyModel {
	return &sshKeyModel{
		ID: types.StringValue(k.ID), Name: types.StringValue(k.Name), PublicKey: pub,
		Type: types.StringValue(k.Type), Fingerprint: types.StringValue(k.Fingerprint), CreatedAt: types.StringValue(k.CreatedAt),
	}
}

func (r *sshKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client == nil {
		resp.Diagnostics.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return
	}
	key, err := r.client.GetSSHKey(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx) // deleted outside Terraform: plan will create it again
			return
		}
		resp.Diagnostics.AddError("Could not read the SSH key", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, sshKeyFromAPI(key, state.PublicKey))...)
}

// Update only records the configured public key after an import: every real change replaces the resource.
func (r *sshKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state sshKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Name.ValueString() != state.Name.ValueString() {
		resp.Diagnostics.AddError("Cannot rename an SSH key", "Change the name by replacing the resource.")
		return
	}
	if msg := checkPublicKey(plan.PublicKey.ValueString()); msg != "" {
		resp.Diagnostics.AddAttributeError(path.Root("public_key"), "Invalid public key", msg)
		return
	}
	fp, err := fingerprintOf(strings.TrimSpace(plan.PublicKey.ValueString()))
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("public_key"), "Invalid public key", "the public key could not be read.")
		return
	}
	if fp != state.Fingerprint.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("public_key"), "Public key does not match the imported key",
			fmt.Sprintf("The configured key has fingerprint %s, but the key in your account (id %s) has %s. Use the matching .pub file, or import the right key id.", fp, state.ID.ValueString(), state.Fingerprint.ValueString()))
		return
	}
	state.PublicKey = plan.PublicKey
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *sshKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sshKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if r.client == nil {
		resp.Diagnostics.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return
	}
	if err := r.client.DeleteSSHKey(ctx, state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Could not remove the SSH key", err.Error()+"\nA key that a server still being created waits for cannot be removed yet; try again when that server is ready.")
	}
}

func (r *sshKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
