package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type Server struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Status        string  `json:"status"`
	Location      string  `json:"location"`
	Image         string  `json:"image"`
	Plan          string  `json:"plan"`
	Billing       string  `json:"billing"`
	Access        string  `json:"access"`
	SSHKeyID      *string `json:"ssh_key_id"`
	IPv4          *string `json:"ipv4"`
	Hostname      *string `json:"hostname"`
	HostnameState *string `json:"hostname_status"`
	FailureReason *string `json:"failure_reason"`
	CreatedAt     string  `json:"created_at"`
	Price         struct {
		Hourly string `json:"hourly"`
		Daily  string `json:"daily"`
	} `json:"price"`
	IPv6 *struct {
		Address string `json:"address"`
	} `json:"ipv6"`
}

type CreateServerRequest struct {
	Name      *string `json:"name,omitempty"`
	Location  string  `json:"location"`
	Image     string  `json:"image"`
	Plan      string  `json:"plan"`
	Billing   string  `json:"billing"`
	Access    string  `json:"access"`
	SSHKeyID  string  `json:"ssh_key_id"`
	UserData  *string `json:"user_data,omitempty"`
	PromoCode *string `json:"promo_code,omitempty"`
}

func (c *Client) CreateServer(ctx context.Context, req CreateServerRequest, idempotencyKey string) (*Server, error) {
	body, _ := json.Marshal(req)
	var out Server
	status, err := c.doStatus(ctx, http.MethodPost, "/servers", strings.NewReader(string(body)), map[string]string{"Idempotency-Key": idempotencyKey}, &out)
	if err != nil {
		return nil, err
	}
	if status == http.StatusAccepted || out.ID == "" {
		return nil, fmt.Errorf("the order was not accepted as an hourly or daily server (HTTP %d)", status)
	}
	return &out, nil
}

func (c *Client) GetServer(ctx context.Context, id string, waitSeconds int) (*Server, error) {
	path := "/servers/" + url.PathEscape(id)
	if waitSeconds > 0 {
		path += fmt.Sprintf("?wait=%d", waitSeconds)
	}
	var out Server
	if err := c.Do(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) DeleteServer(ctx context.Context, id, confirm, idempotencyKey string) error {
	body, _ := json.Marshal(map[string]string{"confirm": confirm})
	err := c.Do(ctx, http.MethodDelete, "/servers/"+url.PathEscape(id), strings.NewReader(string(body)), map[string]string{"Idempotency-Key": idempotencyKey}, nil)
	if err != nil && IsNotFound(err) {
		return nil
	}
	return err
}

func (c *Client) PowerAction(ctx context.Context, id, typ, idempotencyKey string) error {
	if typ != "start" && typ != "stop" {
		return fmt.Errorf("unsupported action %q", typ)
	}
	body, _ := json.Marshal(map[string]string{"type": typ})
	return c.Do(ctx, http.MethodPost, "/servers/"+url.PathEscape(id)+"/actions", strings.NewReader(string(body)), map[string]string{"Idempotency-Key": idempotencyKey}, nil)
}

type PriceEstimate struct {
	PricePerHour string `json:"price_per_hour"`
	PricePerDay  string `json:"price_per_day"`
	FitsBalance  *bool  `json:"fits_balance"`
}

func (c *Client) EstimatePrice(ctx context.Context, location, image, plan, billing, promoCode string) (*PriceEstimate, error) {
	q := url.Values{"location": {location}, "image": {image}, "plan": {plan}, "billing": {billing}}
	if promoCode != "" {
		q.Set("promo_code", promoCode)
	}
	var out PriceEstimate
	if err := c.Do(ctx, http.MethodGet, "/price-estimate?"+q.Encode(), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
