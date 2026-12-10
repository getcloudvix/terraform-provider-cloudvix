package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

var (
	_ resource.Resource                = &snapshotResource{}
	_ resource.ResourceWithImportState = &snapshotResource{}
)

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func NewSnapshotResource() resource.Resource { return &snapshotResource{} }

type snapshotResource struct{ client *client.Client }

type snapshotModel struct {
	ID            types.String `tfsdk:"id"`
	ServerID      types.String `tfsdk:"server_id"`
	Name          types.String `tfsdk:"name"`
	CreateTimeout types.Int64  `tfsdk:"create_timeout_minutes"`
	Status        types.String `tfsdk:"status"`
	CreatedAt     types.String `tfsdk:"created_at"`
	AvailableAt   types.String `tfsdk:"available_at"`
}

func (r *snapshotResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snapshot"
}

func (r *snapshotResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A snapshot of one server (free; at most a few per server, one being created at a time). " +
			"Needs the key rights `snapshots:write` for creating and `snapshots:delete` plus the key permission \"Allow snapshot deletes\" for destroying. " +
			"Snapshots cannot be changed: a new name or server replaces the snapshot. Restoring a server from a snapshot is done in the console. Import with `server_id/snapshot_id`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "Snapshot id.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"server_id": schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Id of the server (`cloudvix_server.x.id`). It must be running or stopped.",
				Validators: []validator.String{stringvalidator.RegexMatches(idRE, "must be a server id")}},
			"name": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace(), stringplanmodifier.UseStateForUnknown()},
				Description: "Name of the snapshot (up to 200 characters). Left out: a name is generated.",
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 200)}},
			"create_timeout_minutes": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(30),
				Description: "How long to wait for the snapshot to become `available` (1 to 180, default 30).",
				Validators:  []validator.Int64{int64validator.Between(1, 180)}},
			"status":       schema.StringAttribute{Computed: true, Description: "`creating`, `available`, `failed` or `deleting`."},
			"created_at":   schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}, Description: "When it was started (UTC)."},
			"available_at": schema.StringAttribute{Computed: true, Description: "When it became available (UTC); empty while creating."},
		},
	}
}

func (r *snapshotResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *snapshotResource) notConfigured(d interface{ AddError(string, string) }) bool {
	if r.client == nil {
		d.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return true
	}
	return false
}

func snapshotFromAPI(s *client.Snapshot, serverID string, prior snapshotModel) *snapshotModel {
	m := &snapshotModel{ID: types.StringValue(s.ID), ServerID: types.StringValue(serverID), Name: types.StringValue(s.Name),
		CreateTimeout: prior.CreateTimeout, Status: types.StringValue(s.Status), CreatedAt: types.StringValue(s.CreatedAt), AvailableAt: strOrNull(s.AvailableAt)}
	if m.CreateTimeout.IsNull() || m.CreateTimeout.IsUnknown() {
		m.CreateTimeout = types.Int64Value(30)
	}
	return m
}

func (r *snapshotResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan snapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	serverID := plan.ServerID.ValueString()
	var name *string
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		n := plan.Name.ValueString()
		name = &n
	}
	snap, err := r.client.CreateSnapshot(ctx, serverID, name, newKey())
	if err != nil {
		msg := err.Error()
		if !definitelyNotOrdered(err) {
			msg += "\n\nThe snapshot may have been started before the connection failed. Check the server's snapshots in the console before applying again."
		}
		resp.Diagnostics.AddError("Could not take the snapshot", msg)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, snapshotFromAPI(snap, serverID, plan))...)

	started := time.Now()
	deadline := started.Add(time.Duration(plan.CreateTimeout.ValueInt64()) * timeoutUnit)
	failures := 0
	for snap.Status == "creating" {
		if time.Now().After(deadline) {
			resp.Diagnostics.AddError("The snapshot did not become available in time",
				"It stays in state as tainted; the next apply replaces it. For slow snapshots raise create_timeout_minutes.")
			return
		}
		// Snapshots take minutes: poll every pollPause at first, then 5 times slower after the first minute.
		interval := pollPause
		if time.Since(started) > timeoutUnit {
			interval = 5 * pollPause
		}
		if err := sleepCtx(ctx, interval); err != nil {
			resp.Diagnostics.AddWarning("Could not confirm that the snapshot is available", "It was started and is saved in state. "+err.Error())
			return
		}
		next, err := r.client.GetSnapshot(ctx, serverID, snap.ID)
		if err != nil {
			var ae *client.APIError
			switch {
			case client.IsNotFound(err):
				resp.State.RemoveResource(ctx)
				resp.Diagnostics.AddError("The snapshot disappeared while it was being created", err.Error())
				return
			case errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403):
				resp.Diagnostics.AddError("Could not check the snapshot (permission)", err.Error()+"\nThe snapshot was started and is saved in state; check the key rights (`read`).")
				return
			case errors.As(err, &ae) && ae.Status == 429:
				// Rate limited: not a failure, wait longer and keep going (until the timeout).
				if serr := sleepCtx(ctx, 5*pollPause); serr != nil {
					return
				}
				continue
			case !transient(err) || failures >= 5:
				resp.Diagnostics.AddWarning("Could not confirm that the snapshot is available",
					"It was started and is saved in state, but waiting failed: "+err.Error()+"\nRun `terraform apply` or `terraform refresh` again.")
				return
			}
			failures++
			if serr := sleepCtx(ctx, pollPause<<uint(failures)); serr != nil {
				return
			}
			continue
		}
		failures = 0
		snap = next
		resp.Diagnostics.Append(resp.State.Set(ctx, snapshotFromAPI(snap, serverID, plan))...)
	}
	if snap.Status != "available" {
		detail := fmt.Sprintf("The snapshot ended in status %q. Nothing is charged for snapshots.", snap.Status)
		if derr := r.deleteSnapshotWithRetry(ctx, serverID, snap.ID, time.Minute); derr != nil {
			// Kept in state for now; a refresh drops a failed snapshot, so the message asks the user to remove it.
			detail += " It could not be removed automatically (" + derr.Error() + "). Delete it in the console, or fix the key permission and run apply again."
			if isForbidden(derr) {
				detail += " " + snapshotDeleteHint
			}
		} else {
			resp.State.RemoveResource(ctx)
		}
		resp.Diagnostics.AddError("The snapshot could not be created", detail)
	}
}

const snapshotDeleteHint = "Deleting snapshots needs a key with the `snapshots:delete` right and the permission \"Allow snapshot deletes\" (set when the key is created)."

func isForbidden(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && ae.Status == 403
}

// deleteSnapshotWithRetry deletes a snapshot, waiting while it is still being created (409), without hammering.
func (r *snapshotResource) deleteSnapshotWithRetry(ctx context.Context, serverID, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := r.client.DeleteSnapshot(ctx, serverID, id)
		if err == nil {
			return nil
		}
		var ae *client.APIError
		if !(errors.As(err, &ae) && ae.Status == 409 && (ae.Code == "snapshot_not_ready" || ae.Code == "action_in_progress")) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		if serr := sleepCtx(ctx, pollPause); serr != nil {
			return serr
		}
	}
}

func (r *snapshotResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state snapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	snap, err := r.client.GetSnapshot(ctx, state.ServerID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx) // deleted outside Terraform (or its server is gone)
			return
		}
		resp.Diagnostics.AddError("Could not read the snapshot", err.Error())
		return
	}
	if snap.Status == "deleting" || snap.Status == "failed" {
		if snap.Status == "failed" {
			resp.Diagnostics.AddWarning("Snapshot has failed", "The snapshot "+snap.ID+" failed and is dropped from state; the next apply takes a new one. Remove the failed one in the console if it is still listed.")
		}
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, snapshotFromAPI(snap, state.ServerID.ValueString(), state))...)
}

// Update only records create_timeout_minutes: everything else replaces the snapshot.
func (r *snapshotResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state snapshotModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.CreateTimeout = plan.CreateTimeout
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *snapshotResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state snapshotModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	serverID, id := state.ServerID.ValueString(), state.ID.ValueString()
	if err := r.deleteSnapshotWithRetry(ctx, serverID, id, deleteTimeout); err != nil {
		detail := err.Error()
		if isForbidden(err) {
			detail += "\n" + snapshotDeleteHint
		}
		resp.Diagnostics.AddError("Could not delete the snapshot", detail)
		return
	}
	deadline := time.Now().Add(deleteTimeout)
	for time.Now().Before(deadline) {
		cur, err := r.client.GetSnapshot(ctx, serverID, id)
		if client.IsNotFound(err) || (err == nil && cur.Status == "deleted") {
			return
		}
		if serr := sleepCtx(ctx, pollPause); serr != nil {
			break
		}
	}
	resp.Diagnostics.AddWarning("The snapshot is still being deleted", "The delete was accepted. It disappears from the list when the data centre has finished.")
}

func (r *snapshotResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(strings.TrimSpace(req.ID), "/")
	if len(parts) != 2 || !idRE.MatchString(parts[0]) || !idRE.MatchString(parts[1]) {
		resp.Diagnostics.AddError("Invalid import id", "Use `terraform import <address> <server_id>/<snapshot_id>`.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
