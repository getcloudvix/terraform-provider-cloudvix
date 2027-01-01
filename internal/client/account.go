package client

import (
	"context"
	"net/http"
)

type Reseller struct {
	DiscountPercent float64 `json:"discount_percent"`
}

type Account struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	Locale      string    `json:"locale"`
	CreatedAt   string    `json:"created_at"`
	ServerLimit *int64    `json:"server_limit"`
	Reseller    *Reseller `json:"reseller"`
}

type Balance struct {
	Currency     string `json:"currency"`
	Balance      string `json:"balance"`
	OwnBalance   string `json:"own_balance"`
	BonusBalance string `json:"bonus_balance"`
	Runway       struct {
		DaysLeft       *int64 `json:"days_left"`
		DailyBurn      string `json:"daily_burn"`
		ProjectedMonth string `json:"projected_month"`
		Capped         bool   `json:"capped"`
	} `json:"runway"`
	AutoTopUp *struct {
		Enabled bool `json:"enabled"`
	} `json:"auto_top_up"`
	Reseller *Reseller `json:"reseller"`
}

func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	var out Account
	if err := c.Do(ctx, http.MethodGet, "/account", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetBalance(ctx context.Context) (*Balance, error) {
	var out Balance
	if err := c.Do(ctx, http.MethodGet, "/balance", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
