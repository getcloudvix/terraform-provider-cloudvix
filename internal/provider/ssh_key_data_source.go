package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

func NewSSHKeyDataSource() datasource.DataSource { return &sshKeyDS{} }

type sshKeyDS struct{ client *client.Client }

type sshKeyDSModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Type        types.String `tfsdk:"type"`
	Fingerprint types.String `tfsdk:"fingerprint"`
	CreatedAt   types.String `tfsdk:"created_at"`
}

func (d *sshKeyDS) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_key"
}

func (d *sshKeyDS) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Finds one SSH key of your account by `id` or by `name` (exactly one of them). Needs the `read` right.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Optional: true, Computed: true, Description: "Key id.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1), stringvalidator.ExactlyOneOf(path.MatchRoot("name"))}},
			"name":        schema.StringAttribute{Optional: true, Computed: true, Description: "Key name (must be unique in your account for this lookup).", Validators: []validator.String{stringvalidator.LengthAtLeast(1)}},
			"type":        schema.StringAttribute{Computed: true, Description: "Key type, e.g. `ssh-ed25519`."},
			"fingerprint": schema.StringAttribute{Computed: true, Description: "SHA-256 fingerprint, as `ssh-keygen -lf` shows it."},
			"created_at":  schema.StringAttribute{Computed: true, Description: "When the key was added (UTC)."},
		},
	}
}

func (d *sshKeyDS) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return
	}
	d.client = c
}

func (d *sshKeyDS) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg sshKeyDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d.client == nil {
		resp.Diagnostics.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return
	}
	var found *client.SSHKey
	if !cfg.ID.IsNull() {
		k, err := d.client.GetSSHKey(ctx, cfg.ID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Could not read the SSH key", err.Error())
			return
		}
		found = k
	} else {
		keys, err := d.client.ListSSHKeys(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Could not list SSH keys", err.Error())
			return
		}
		var matches []client.SSHKey
		for _, k := range keys {
			if k.Name == cfg.Name.ValueString() {
				matches = append(matches, k)
			}
		}
		switch len(matches) {
		case 0:
			resp.Diagnostics.AddError("SSH key not found", fmt.Sprintf("No SSH key named %q in your account.", cfg.Name.ValueString()))
			return
		case 1:
			found = &matches[0]
		default:
			resp.Diagnostics.AddError("More than one SSH key has this name", fmt.Sprintf("%d keys are named %q; look it up by id instead.", len(matches), cfg.Name.ValueString()))
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &sshKeyDSModel{
		ID: types.StringValue(found.ID), Name: types.StringValue(found.Name), Type: types.StringValue(found.Type),
		Fingerprint: types.StringValue(found.Fingerprint), CreatedAt: types.StringValue(found.CreatedAt),
	})...)
}
