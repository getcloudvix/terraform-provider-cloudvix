package provider

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/client"
)

var _ resource.ResourceWithModifyPlan = &serverResource{}

var upgradeTimeout = 15 * time.Minute

func replacesServer(plan, state serverModel) bool {
	pairs := [][2]types.String{
		{plan.Name, state.Name}, {plan.Location, state.Location}, {plan.Image, state.Image},
		{plan.Billing, state.Billing}, {plan.SSHKeyID, state.SSHKeyID},
	}
	if !state.UserData.IsNull() {
		pairs = append(pairs, [2]types.String{plan.UserData, state.UserData})
	}
	for _, p := range pairs {
		if !p[0].Equal(p[1]) {
			return true
		}
	}
	return false
}

func (r *serverResource) tooExpensive(plan, price string) (string, error) {
	over, err := r.client.ExceedsMaxHourlyPrice(price)
	if err != nil || !over {
		return "", err
	}
	return fmt.Sprintf("Plan %s costs %s EUR per hour; the provider limit is %s EUR. Nothing was changed.", plan, price, r.client.MaxHourlyPrice.FloatString(4)), nil
}

func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Plan.Equal(state.Plan) {
		if replacesServer(plan, state) {
			r.promoStillWorks(ctx, plan, &resp.Diagnostics)
		}
		return
	}
	replace := func(why string) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("plan"))
		if why != "" {
			resp.Diagnostics.AddAttributeWarning(path.Root("plan"), "This plan change replaces the server",
				why+" The server is destroyed and a new one is ordered: the data on its disk is lost.")
		}
	}
	if plan.Plan.IsUnknown() {
		replace("The new plan is not known yet.")
		return
	}
	if replacesServer(plan, state) {
		why := ""
		if plan.UserData.IsUnknown() {
			why = "`user_data` is not known yet."
		}
		if r.client != nil && orderKnown(plan) {
			if !r.newOrderPossible(ctx, plan, &resp.Diagnostics) {
				return
			}
		}
		replace(why)
		return
	}
	if r.notConfigured(&resp.Diagnostics) {
		return
	}
	keep := func() {
		if !state.IPv4.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ipv4"), state.IPv4)...)
		}
		if !state.Hostname.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("hostname"), state.Hostname)...)
		}
	}
	target := plan.Plan.ValueString()
	info, err := r.client.GetPlanInfo(ctx, state.ID.ValueString())
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Could not check whether the plan can be changed in place", err.Error())
			return
		}
		info = nil
	}
	if info != nil && (info.Plan == target || upgrading(info, target)) {
		keep()
		return
	}
	if info != nil {
		if option := info.Option(target); option != nil {
			if msg, err := r.tooExpensive(target, option.PricePerHour); err != nil {
				resp.Diagnostics.AddError("Could not check the price", err.Error())
			} else if msg != "" {
				resp.Diagnostics.AddError("Server is more expensive than max_hourly_price", msg)
			} else {
				keep()
			}
			return
		}
	}
	cat, err := r.client.GetCatalog(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Could not read the Cloudvix catalog", err.Error())
		return
	}
	smaller := isSmaller(cat, target, state.Plan.ValueString())
	reason := ""
	if info != nil && info.UnavailableReason != nil {
		reason = *info.UnavailableReason
	}
	held := reason == "account_on_hold" || reason == "abuse_stopped"
	if held || (!smaller && reason != "plan_change_unsupported") {
		why := "it is not offered as an upgrade for this server"
		if reason != "" {
			why = fmt.Sprintf("Cloudvix answered %q", reason)
		}
		resp.Diagnostics.AddAttributeError(path.Root("plan"), "The plan cannot be changed right now",
			fmt.Sprintf("Plan %s cannot be applied: %s. Nothing was changed. Try again later, or keep the current plan.", target, why))
		return
	}
	if !r.newOrderPossible(ctx, plan, &resp.Diagnostics) {
		return
	}
	if smaller {
		replace("A server cannot move to a smaller plan.")
		return
	}
	replace("This server cannot be upgraded in place.")
}

func orderKnown(m serverModel) bool {
	return !m.Location.IsUnknown() && !m.Image.IsUnknown() && !m.Plan.IsUnknown() && !m.Billing.IsUnknown()
}

func (r *serverResource) newOrderPossible(ctx context.Context, m serverModel, diags *diag.Diagnostics) bool {
	cat, err := r.client.GetCatalog(ctx)
	if err != nil {
		diags.AddError("Could not read the Cloudvix catalog", err.Error())
		return false
	}
	location, image, target := m.Location.ValueString(), m.Image.ValueString(), m.Plan.ValueString()
	msg := checkAgainstCatalog(cat, location, image, target)
	if msg == "" {
		msg = r.cannotOrder(ctx, cat, location, image, target, m.Billing.ValueString())
	}
	if msg == "" {
		r.promoStillWorks(ctx, m, diags)
		if diags.HasError() {
			return false
		}
	}
	if msg != "" {
		diags.AddAttributeError(path.Root("plan"), "The new server could not be ordered", msg+" Nothing was changed.")
		return false
	}
	return true
}

func (r *serverResource) promoStillWorks(ctx context.Context, m serverModel, diags *diag.Diagnostics) {
	if r.client == nil || !orderKnown(m) || m.PromoCode.IsNull() || m.PromoCode.IsUnknown() {
		return
	}
	_, err := r.client.EstimatePrice(ctx, m.Location.ValueString(), m.Image.ValueString(), m.Plan.ValueString(), m.Billing.ValueString(), m.PromoCode.ValueString())
	switch {
	case err == nil:
	case isPromoRefusal(err):
		addPromoError(diags, err, "Nothing was changed: the server is not replaced.")
	default:
		diags.AddAttributeError(path.Root("promo_code"), "Could not check the promo code", err.Error()+"\n\nNothing was changed.")
	}
}

func upgrading(info *client.PlanInfo, target string) bool {
	return info.Change != nil && info.Change.Status == "in_progress" && info.Change.ToPlan == target
}

func isSmaller(cat *client.Catalog, target, current string) bool {
	var t, c *client.Plan
	for i := range cat.Plans {
		switch cat.Plans[i].Code {
		case target:
			t = &cat.Plans[i]
		case current:
			c = &cat.Plans[i]
		}
	}
	if t == nil || c == nil {
		return false
	}
	tp, tok := new(big.Rat).SetString(t.Prices.Monthly)
	cp, cok := new(big.Rat).SetString(c.Prices.Monthly)
	return t.VCPU < c.VCPU || t.RAMGB < c.RAMGB || t.DiskGB < c.DiskGB || (tok && cok && tp.Cmp(cp) < 0)
}

func (r *serverResource) cannotOrder(ctx context.Context, cat *client.Catalog, location, image, target, billing string) string {
	for _, p := range cat.Plans {
		if p.Code == target && p.Availability[location] != "" && p.Availability[location] != "available" {
			return fmt.Sprintf("Plan %s is not available in location %s now.", target, location)
		}
	}
	est, err := r.client.EstimatePrice(ctx, location, image, target, billing, "")
	if err != nil {
		return "Could not check the price: " + err.Error() + "."
	}
	if est.FitsBalance != nil && !*est.FitsBalance {
		return fmt.Sprintf("The balance does not cover a server on plan %s.", target)
	}
	msg, err := r.tooExpensive(target, est.PricePerHour)
	if err != nil {
		return "Could not check the price: " + err.Error() + "."
	}
	return msg
}

func (r *serverResource) upgradePlan(ctx context.Context, srv *client.Server, target string) (string, error) {
	info, err := r.client.GetPlanInfo(ctx, srv.ID)
	if err != nil {
		return "", err
	}
	if upgrading(info, target) {
		return r.waitForUpgrade(ctx, srv.ID, info.Change)
	}
	if info.Plan == target {
		return "", nil
	}
	option := info.Option(target)
	if option == nil {
		reason := "not an upgrade offered for this server"
		if info.UnavailableReason != nil {
			reason = *info.UnavailableReason
		}
		return "", fmt.Errorf("plan %s cannot be applied: %s. Nothing was changed", target, reason)
	}
	if msg, err := r.tooExpensive(target, option.PricePerHour); err != nil {
		return "", err
	} else if msg != "" {
		return "", errors.New(msg)
	}
	before := ""
	if info.Change != nil {
		before = info.Change.ID
	}
	change, err := r.client.UpgradePlan(ctx, srv.ID, target, srv.Name, option.PricePerHour, newKey())
	if err != nil {
		cur, gerr := r.client.GetPlanInfo(ctx, srv.ID)
		if gerr != nil || cur.Change == nil || cur.Change.ID == before || cur.Change.ToPlan != target {
			return "", err
		}
		change = cur.Change
	}
	return r.waitForUpgrade(ctx, srv.ID, change)
}

func (r *serverResource) waitForUpgrade(ctx context.Context, id string, change *client.PlanChange) (string, error) {
	deadline := time.Now().Add(upgradeTimeout)
	for change.Status == "in_progress" {
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%w while the plan was changing. It continues on its own: run `terraform apply` again in a few minutes", errTimeout)
		}
		if err := sleepCtx(ctx, 5*pollPause); err != nil {
			return "", err
		}
		cur, err := r.client.GetPlanInfo(ctx, id)
		if err != nil {
			if !transient(err) {
				return "", err
			}
			continue
		}
		if cur.Change != nil {
			if cur.Change.ID != change.ID {
				return "", errors.New("another plan change was started for this server: run `terraform apply` again")
			}
			change = cur.Change
		}
	}
	reason := ""
	if change.Error != nil {
		reason = *change.Error
	}
	if change.Status != "done" {
		return "", fmt.Errorf("the plan change failed (%s). The server keeps its old price; check its plan before trying again", reason)
	}
	if reason == "reboot_failed" {
		return "The server is upgraded but could not be restarted: restart it yourself to use the new size.", nil
	}
	return "", nil
}
