package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

type PlanOption struct {
	Plan         string `json:"plan"`
	PricePerHour string `json:"price_per_hour"`
}

type PlanChange struct {
	ID     string  `json:"id"`
	ToPlan string  `json:"to_plan"`
	Status string  `json:"status"`
	Error  *string `json:"error"`
}

type PlanInfo struct {
	Plan              string       `json:"plan"`
	Options           []PlanOption `json:"options"`
	UnavailableReason *string      `json:"unavailable_reason"`
	Change            *PlanChange  `json:"change"`
}

func (i *PlanInfo) Option(plan string) *PlanOption {
	for k := range i.Options {
		if i.Options[k].Plan == plan {
			return &i.Options[k]
		}
	}
	return nil
}

func planPath(id string) string { return "/servers/" + url.PathEscape(id) + "/plan" }

func (c *Client) GetPlanInfo(ctx context.Context, id string) (*PlanInfo, error) {
	var out PlanInfo
	if err := c.Do(ctx, http.MethodGet, planPath(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpgradePlan(ctx context.Context, id, plan, confirm, acceptedPerHour, idempotencyKey string) (*PlanChange, error) {
	body, _ := json.Marshal(map[string]string{"plan": plan, "confirm": confirm, "accepted_price_per_hour": acceptedPerHour})
	var out struct {
		Change PlanChange `json:"change"`
	}
	if err := c.Do(ctx, http.MethodPost, planPath(id), strings.NewReader(string(body)), map[string]string{"Idempotency-Key": idempotencyKey}, &out); err != nil {
		return nil, err
	}
	return &out.Change, nil
}
