package provider

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

var (
	_ resource.Resource                = &serverResource{}
	_ resource.ResourceWithImportState = &serverResource{}
)

func NewServerResource() resource.Resource { return &serverResource{} }

type serverResource struct{ client *client.Client }

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

var (
	pollWaitSeconds = 20
	pollPause       = time.Second
	deleteTimeout   = 5 * time.Minute
	timeoutUnit     = time.Minute
)

type serverModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Location      types.String `tfsdk:"location"`
	Image         types.String `tfsdk:"image"`
	Plan          types.String `tfsdk:"plan"`
	Billing       types.String `tfsdk:"billing"`
	SSHKeyID      types.String `tfsdk:"ssh_key_id"`
	UserData      types.String `tfsdk:"user_data"`
	PromoCode     types.String `tfsdk:"promo_code"`
	PowerState    types.String `tfsdk:"power_state"`
	CreateTimeout types.Int64  `tfsdk:"create_timeout_minutes"`
	Status        types.String `tfsdk:"status"`
	IPv4          types.String `tfsdk:"ipv4"`
	IPv6          types.String `tfsdk:"ipv6"`
	Hostname      types.String `tfsdk:"hostname"`
	HostnameState types.String `tfsdk:"hostname_status"`
	PriceHourly   types.String `tfsdk:"price_hourly"`
	PriceDaily    types.String `tfsdk:"price_daily"`
	CreatedAt     types.String `tfsdk:"created_at"`
}

func (r *serverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func computedStr(desc string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: desc}
}

func stableStr(desc string) schema.StringAttribute {
	return schema.StringAttribute{Computed: true, Description: desc, PlanModifiers: []planmodifier.String{keepStateModifier{}}}
}

type keepStateModifier struct{}

func (keepStateModifier) Description(context.Context) string {
	return "Keeps the stored value while the server exists and is not replaced."
}
func (m keepStateModifier) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }
func (keepStateModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.StateValue.IsNull() || !req.PlanValue.IsUnknown() || !req.ConfigValue.IsNull() {
		return
	}

	for _, name := range []string{"name", "location", "image", "plan", "billing", "ssh_key_id", "user_data"} {
		var planned, stored types.String
		if req.Plan.GetAttribute(ctx, path.Root(name), &planned).HasError() || req.State.GetAttribute(ctx, path.Root(name), &stored).HasError() {
			return
		}
		if !planned.IsUnknown() && !planned.Equal(stored) {
			return
		}
	}
	resp.PlanValue = req.StateValue
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A Cloudvix virtual server, ordered with an SSH key and paid hourly or daily from your prepaid balance. " +
			"Changing `plan` to a bigger one upgrades the server in place (it keeps its disk and address, a running server restarts once, and there is no way back to a smaller plan). " +
			"A smaller plan, or a change of `name`, `location`, `image`, `billing` or `ssh_key_id`, destroys and recreates the server (the plan says so); `power_state` changes in place. " +
			"Needs an API key with `servers:write`, `servers:power` and `servers:delete` (and `servers:user_data` when `user_data` is used). " +
			"Monthly and yearly servers need a card payment and cannot be created by Terraform. Password access is not supported: the password cannot be read back safely, so use an SSH key.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, Description: "Server id.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace(), stringplanmodifier.UseStateForUnknown()},
				Description: "Hostname: 1 to 63 lower-case letters, digits and dashes. Left out: a name like `cvx-7f3a` is generated.",
				Validators:  []validator.String{stringvalidator.LengthBetween(1, 63), stringvalidator.RegexMatches(nameRE, "must be lower-case letters, digits and dashes, not starting or ending with a dash")}},
			"location": schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Location code, e.g. `DE`. See the `cloudvix_locations` data source."},
			"image":    schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Operating system, e.g. `ubuntu-24.04`. See `cloudvix_images`."},
			"plan":     schema.StringAttribute{Required: true, Description: "Plan code. See `cloudvix_plans`. A bigger plan is applied in place; a smaller one replaces the server."},
			"billing": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("hourly"), PlanModifiers: replace,
				Description: "`hourly` (default) or `daily`, both paid from the prepaid balance.",
				Validators:  []validator.String{stringvalidator.OneOf("hourly", "daily")}},
			"ssh_key_id": schema.StringAttribute{Required: true, PlanModifiers: replace, Description: "Id of a `cloudvix_ssh_key`. Servers ordered with a key accept only that key over SSH."},
			"user_data": schema.StringAttribute{Optional: true, Sensitive: true, PlanModifiers: []planmodifier.String{replaceUnlessStateNull{}},
				Description: "Optional cloud-init user data (up to 12 KiB). Changing or removing it replaces the server (it only runs at first boot). It runs as root once at first boot, needs the key right `servers:user_data`, is stored in state (keep your state private) and cannot be read back from the API: after `terraform import` the configured value is just recorded.",
				Validators:  []validator.String{stringvalidator.LengthAtMost(12288)}},
			"promo_code": schema.StringAttribute{Optional: true,
				Description: "Optional promo code or a friend's invite code (4 to 16 letters and digits) for a discount on the first month of this server. Sent only when the server is ordered: changing or removing it later changes nothing on the server and does not replace it. A code that does not work refuses the order. A code works once per account, so before you replace the server, remove `promo_code`. `max_hourly_price` is compared with the price without the discount.",
				Validators:  []validator.String{stringvalidator.LengthBetween(4, 16)}},
			"power_state": schema.StringAttribute{Optional: true, Computed: true,
				Description: "`running` or `stopped`. Changing it starts or stops the server in place. A stopped server is still billed.",
				Validators:  []validator.String{stringvalidator.OneOf("running", "stopped")}},
			"create_timeout_minutes": schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(10),
				Description: "How long to wait for the new server to become `running` (1 to 60, default 10). On timeout the resource is marked tainted and the next apply replaces it.",
				Validators:  []validator.Int64{int64validator.Between(1, 60)}},
			"status":          computedStr("`pending`, `provisioning`, `running`, `stopped`, `failed`, `deleting`."),
			"ipv4":            stableStr("Public IPv4 address (SSH always uses the IP)."),
			"ipv6":            computedStr("IPv6 address, when the server has one."),
			"hostname":        stableStr("Free test name on `clvx.app` that points at the IP. For production, point your own domain at `ipv4` with an A record."),
			"hostname_status": computedStr("`ready`, `pending` or `failed`."),
			"price_hourly":    stableStr("Price per hour in euros."),
			"price_daily":     stableStr("Price per day in euros."),
			"created_at":      schema.StringAttribute{Computed: true, Description: "When the server was ordered (UTC).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
	}
}

type replaceUnlessStateNull struct{}

func (replaceUnlessStateNull) Description(context.Context) string {
	return "Replaces the resource when the value changes."
}
func (m replaceUnlessStateNull) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (replaceUnlessStateNull) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() && !req.PlanValue.IsNull() {
		return
	}
	if req.StateValue.ValueString() != req.PlanValue.ValueString() || req.StateValue.IsNull() != req.PlanValue.IsNull() {
		resp.RequiresReplace = true
	}
}

func (r *serverResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *serverResource) notConfigured(d interface{ AddError(string, string) }) bool {
	if r.client == nil {
		d.AddError("Provider is not configured", "Set api_key and api_url from known values or the environment.")
		return true
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func transient(err error) bool {
	var ae *client.APIError
	if errors.As(err, &ae) {
		return ae.Status == 429 || ae.Status >= 500
	}
	return err != nil && !errors.Is(err, context.Canceled)
}

func definitelyNotOrdered(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 408 && ae.Status != 429
}

func isPromoRefusal(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && strings.HasPrefix(ae.Code, "promo_")
}

func addPromoError(diags *diag.Diagnostics, err error, outcome string) {
	diags.AddAttributeError(path.Root("promo_code"), "The promo code cannot be used",
		err.Error()+"\n\n"+outcome+" Remove `promo_code` from the configuration and apply again to order at the normal price.")
}

func isBusy(err error) bool {
	var ae *client.APIError
	return errors.As(err, &ae) && ae.Status == 409 && (ae.Code == "invalid_state" || ae.Code == "action_in_progress")
}

func (r *serverResource) deleteWithRetry(ctx context.Context, id, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := r.client.DeleteServer(ctx, id, name, newKey())
		if err == nil {
			return nil
		}
		if !isBusy(err) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (the server is still busy; run apply again in a few minutes)", err)
		}
		if serr := sleepCtx(ctx, pollPause); serr != nil {
			return serr
		}
	}
}

func newKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("tf-%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	loc, img, pl, billing := plan.Location.ValueString(), plan.Image.ValueString(), plan.Plan.ValueString(), plan.Billing.ValueString()

	cat, err := r.client.GetCatalog(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the Cloudvix catalog", err.Error())
		return
	}
	if msg := checkAgainstCatalog(cat, loc, img, pl); msg != "" {
		resp.Diagnostics.AddError("Invalid server settings", msg)
		return
	}

	est, err := r.client.EstimatePrice(ctx, loc, img, pl, billing, "")
	if err != nil {
		resp.Diagnostics.AddError("Could not check the price", err.Error())
		return
	}
	if over, err := r.client.ExceedsMaxHourlyPrice(est.PricePerHour); err != nil {
		resp.Diagnostics.AddError("Could not check the price", err.Error())
		return
	} else if over {
		resp.Diagnostics.AddError("Server is more expensive than max_hourly_price",
			fmt.Sprintf("Plan %s costs %s EUR per hour; the provider limit is %s EUR. Nothing was ordered.", pl, est.PricePerHour, r.client.MaxHourlyPrice.FloatString(4)))
		return
	}

	body := client.CreateServerRequest{Location: loc, Image: img, Plan: pl, Billing: billing, Access: "ssh_key", SSHKeyID: plan.SSHKeyID.ValueString()}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		n := plan.Name.ValueString()
		body.Name = &n
	}
	if !plan.UserData.IsNull() {
		u := plan.UserData.ValueString()
		body.UserData = &u
	}
	if !plan.PromoCode.IsNull() {
		p := plan.PromoCode.ValueString()
		body.PromoCode = &p
	}
	srv, err := r.client.CreateServer(ctx, body, newKey())
	if err != nil {
		if isPromoRefusal(err) {
			addPromoError(&resp.Diagnostics, err, "Nothing was ordered.")
			return
		}
		msg := err.Error()
		if !definitelyNotOrdered(err) {
			msg += "\n\nThe order may have reached Cloudvix before the connection failed. Check your servers list (console or `GET /v1/servers`) before running apply again, so you are not charged for two servers."
		}
		resp.Diagnostics.AddError("Could not order the server", msg)
		return
	}

	if r.client.MaxHourlyPrice != nil {
		over, perr := r.client.ExceedsMaxHourlyPrice(srv.Price.Hourly)
		if perr != nil || over {
			derr := r.deleteWithRetry(ctx, srv.ID, srv.Name, 2*time.Minute)
			detail := fmt.Sprintf("The price at order time was %q EUR per hour, above max_hourly_price (%s EUR) or unreadable.", srv.Price.Hourly, r.client.MaxHourlyPrice.FloatString(4))
			if derr != nil {
				detail += " The new server could not be removed automatically (" + derr.Error() + "): delete it yourself in the console."
			} else {
				detail += " The new server was deleted again."
			}
			resp.Diagnostics.AddError("Server is more expensive than max_hourly_price", detail)
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, createState(srv, plan))...)

	deadline := time.Now().Add(time.Duration(plan.CreateTimeout.ValueInt64()) * timeoutUnit)
	last, err := r.waitForStatus(ctx, srv, deadline, "running", "stopped")
	if last != nil {
		srv = last
		resp.Diagnostics.Append(resp.State.Set(ctx, createState(srv, plan))...)
	}
	if err != nil {
		switch {
		case srv.Status == "failed":
			detail := err.Error()
			if derr := r.deleteWithRetry(ctx, srv.ID, srv.Name, 2*time.Minute); derr != nil {
				detail += "\n\nThe failed record could not be removed automatically (" + derr.Error() + "): delete it manually in the console."
			}
			resp.State.RemoveResource(ctx)
			resp.Diagnostics.AddError("The server could not be created", detail)
		case errors.Is(err, errTimeout):
			resp.Diagnostics.AddError("The server did not become ready in time", err.Error())
		default:

			resp.Diagnostics.AddWarning("Could not confirm that the server is running",
				"The server was ordered and is saved in state, but waiting failed: "+err.Error()+"\nRun `terraform apply` or `terraform refresh` again to pick up its status and address.")
		}
		return
	}

	if plan.PowerState.ValueString() == "stopped" && srv.Status == "running" {
		if err := r.power(ctx, srv, "stop", deadline); err != nil {
			resp.Diagnostics.AddWarning("Could not stop the server", "The server is running and saved in state; `power_state = \"stopped\"` will be applied on the next apply. "+err.Error())
		}
		if cur, gerr := r.client.GetServer(ctx, srv.ID, 0); gerr == nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, createState(cur, plan))...)
		}
	}
}

func checkAgainstCatalog(cat *client.Catalog, loc, img, plan string) string {
	var locs, plans, imgs []string
	locOK, planOK, imgOK := false, false, false
	for _, l := range cat.Locations {
		locs = append(locs, l.Code)
		locOK = locOK || l.Code == loc
	}
	for _, p := range cat.Plans {
		plans = append(plans, p.Code)
		planOK = planOK || p.Code == plan
	}
	for _, i := range cat.Images {
		imgs = append(imgs, i.Slug)
		if i.Slug == img {
			imgOK = true
			if locOK && len(i.Locations) > 0 {
				found := false
				for _, l := range i.Locations {
					found = found || l == loc
				}
				if !found {
					return fmt.Sprintf("image %q is not offered in location %q (offered in: %s).", img, loc, strings.Join(i.Locations, ", "))
				}
			}
		}
	}
	switch {
	case !locOK:
		return fmt.Sprintf("unknown location %q. Valid locations: %s.", loc, strings.Join(locs, ", "))
	case !imgOK:
		return fmt.Sprintf("unknown image %q. Valid images: %s.", img, strings.Join(imgs, ", "))
	case !planOK:
		return fmt.Sprintf("unknown plan %q. Valid plans: %s.", plan, strings.Join(plans, ", "))
	}
	return ""
}

var errTimeout = errors.New("timed out")

func (r *serverResource) waitForStatus(ctx context.Context, srv *client.Server, deadline time.Time, want ...string) (*client.Server, error) {
	failures := 0
	for {
		for _, w := range want {
			if srv.Status == w {
				return srv, nil
			}
		}
		switch srv.Status {
		case "failed":
			reason := "unknown"
			if srv.FailureReason != nil {
				reason = *srv.FailureReason
			}
			return srv, fmt.Errorf("the server could not be created (reason: %s). Nothing was charged.", reason)
		case "deleting", "deleted":
			return srv, fmt.Errorf("the server is being deleted (status %s)", srv.Status)
		}
		if time.Now().After(deadline) {
			return srv, fmt.Errorf("%w while the server was %q. It stays in state as tainted; the next apply replaces it. For slow orders raise create_timeout_minutes or write to support", errTimeout, srv.Status)
		}
		started := time.Now()
		next, err := r.client.GetServer(ctx, srv.ID, pollWaitSeconds)
		pause := pollPause
		if err != nil {
			if ctx.Err() != nil {
				return srv, ctx.Err()
			}
			failures++
			if !transient(err) || failures > 5 {
				return srv, err
			}
			pause = pollPause << uint(failures)
			if pause > 30*time.Second {
				pause = 30 * time.Second
			}
		} else {
			failures = 0
			srv = next
			if elapsed := time.Since(started); elapsed < pollPause {
				pause = pollPause - elapsed
			} else {
				pause = 0
			}
		}
		if pause > 0 {
			if err := sleepCtx(ctx, pause); err != nil {
				return srv, err
			}
		}
	}
}

func (r *serverResource) power(ctx context.Context, srv *client.Server, typ string, deadline time.Time) error {
	for {
		err := r.client.PowerAction(ctx, srv.ID, typ, newKey())
		if err == nil {
			break
		}
		if !isBusy(err) || time.Now().After(deadline) {
			return err
		}
		if serr := sleepCtx(ctx, pollPause); serr != nil {
			return serr
		}
	}
	want := "stopped"
	if typ == "start" {
		want = "running"
	}
	cur, err := r.client.GetServer(ctx, srv.ID, 0)
	if err != nil {
		return err
	}
	_, err = r.waitForStatus(ctx, cur, deadline, want)
	return err
}

func powerStateOf(status string, prior types.String) types.String {
	switch status {
	case "stopped":
		return types.StringValue("stopped")
	case "running", "pending", "provisioning":
		return types.StringValue("running")
	}
	return prior
}

func createState(s *client.Server, plan serverModel) *serverModel {
	m := serverFromAPI(s, plan)
	if !plan.PowerState.IsNull() && !plan.PowerState.IsUnknown() {
		m.PowerState = plan.PowerState
	}
	if m.PowerState.IsUnknown() || m.PowerState.IsNull() {
		m.PowerState = types.StringValue("running")
	}
	return m
}

func strOrNull(p *string) types.String {
	if p == nil || *p == "" {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

func serverFromAPI(s *client.Server, prior serverModel) *serverModel {
	m := &serverModel{
		ID: types.StringValue(s.ID), Name: types.StringValue(s.Name), Location: types.StringValue(s.Location), Image: types.StringValue(s.Image),
		Plan: types.StringValue(s.Plan), Billing: types.StringValue(s.Billing), SSHKeyID: strOrNull(s.SSHKeyID),
		UserData: prior.UserData, PromoCode: prior.PromoCode, CreateTimeout: prior.CreateTimeout,
		PowerState: powerStateOf(s.Status, prior.PowerState), Status: types.StringValue(s.Status),
		IPv4: strOrNull(s.IPv4), IPv6: types.StringNull(), Hostname: strOrNull(s.Hostname), HostnameState: strOrNull(s.HostnameState),
		PriceHourly: types.StringValue(s.Price.Hourly), PriceDaily: types.StringValue(s.Price.Daily), CreatedAt: types.StringValue(s.CreatedAt),
	}
	if s.IPv6 != nil {
		m.IPv6 = strOrNull(&s.IPv6.Address)
	}
	if m.CreateTimeout.IsNull() || m.CreateTimeout.IsUnknown() {
		m.CreateTimeout = types.Int64Value(10)
	}
	return m
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	srv, err := r.client.GetServer(ctx, state.ID.ValueString(), 0)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read the server", err.Error())
		return
	}
	if srv.Status == "deleted" || srv.Status == "deleting" {
		resp.State.RemoveResource(ctx)
		return
	}
	if srv.Status == "failed" {
		resp.Diagnostics.AddWarning("Server has failed", fmt.Sprintf("Server %s is in status failed. Nothing was charged; replace it with `terraform apply -replace=<address>`.", srv.ID))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, serverFromAPI(srv, state))...)
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	srv, err := r.client.GetServer(ctx, state.ID.ValueString(), 0)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the server", err.Error())
		return
	}
	want := plan.PowerState.ValueString()
	if target := plan.Plan.ValueString(); target != srv.Plan {
		warning, err := r.upgradePlan(ctx, srv, target)
		if err != nil {
			resp.Diagnostics.AddError("Could not change the plan", err.Error())
			return
		}
		if warning != "" {
			resp.Diagnostics.AddWarning("Restart needed", warning)
		}
		if srv, err = r.client.GetServer(ctx, state.ID.ValueString(), 0); err != nil {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("plan"), target)...)
			resp.Diagnostics.AddError("Could not read the server", err.Error())
			return
		}
		upgraded := serverFromAPI(srv, state)
		upgraded.UserData, upgraded.PromoCode = plan.UserData, plan.PromoCode
		resp.Diagnostics.Append(resp.State.Set(ctx, upgraded)...)
	}
	deadline := time.Now().Add(10 * time.Minute)
	if srv.Status == "pending" || srv.Status == "provisioning" {
		if srv, err = r.waitForStatus(ctx, srv, deadline, "running", "stopped"); err != nil {
			resp.Diagnostics.AddError("The server is not ready yet", err.Error())
			return
		}
	}
	switch {
	case want == "stopped" && srv.Status == "running":
		err = r.power(ctx, srv, "stop", deadline)
	case want == "running" && srv.Status == "stopped":
		err = r.power(ctx, srv, "start", deadline)
	}
	if err != nil {
		resp.Diagnostics.AddError("Could not change the power state", err.Error())
		return
	}
	srv, err = r.client.GetServer(ctx, state.ID.ValueString(), 0)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the server", err.Error())
		return
	}
	if plan.PowerState.IsUnknown() {
		plan.PowerState = state.PowerState
	}
	plan.PowerState = powerStateOf(srv.Status, plan.PowerState)
	out := serverFromAPI(srv, plan)
	out.UserData = plan.UserData
	resp.Diagnostics.Append(resp.State.Set(ctx, out)...)
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || r.notConfigured(&resp.Diagnostics) {
		return
	}
	id, name := state.ID.ValueString(), state.Name.ValueString()
	deadline := time.Now().Add(deleteTimeout)
	if err := r.deleteWithRetry(ctx, id, name, deleteTimeout); err != nil {
		resp.Diagnostics.AddError("Could not delete the server", err.Error())
		return
	}

	for time.Now().Before(deadline) {
		cur, err := r.client.GetServer(ctx, id, 0)
		if client.IsNotFound(err) || (err == nil && cur.Status == "deleted") {
			return
		}
		if serr := sleepCtx(ctx, pollPause); serr != nil {
			break
		}
	}
	resp.Diagnostics.AddWarning("The server is still being deleted", "The delete was accepted and billing ends, but the data centre has not confirmed yet. It disappears from your list when it is done.")
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
