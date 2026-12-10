package client

import (
	"context"
	"net/http"
)

// Catalog is GET /catalog: locations, images and plans in one answer.
type Catalog struct {
	Locations []Location `json:"locations"`
	Images    []Image    `json:"images"`
	Plans     []Plan     `json:"plans"`
	// APIBilling lists the billing periods that can be ordered through the API.
	APIBilling []string `json:"api_billing"`
}

type Location struct {
	Code         string `json:"code"`
	Country      string `json:"country"`
	City         string `json:"city"`
	Provisioning struct {
		TypicalMinutes   int64 `json:"typical_minutes"`
		SlowAfterMinutes int64 `json:"slow_after_minutes"`
		Measured         bool  `json:"measured"`
	} `json:"provisioning"`
}

type Image struct {
	Slug      string   `json:"slug"`
	Family    string   `json:"family"`
	Version   string   `json:"version"`
	Locations []string `json:"locations"`
}

type Plan struct {
	Code     string  `json:"code"`
	Name     string  `json:"plan_name"`
	Line     *string `json:"plan_line"`
	Family   string  `json:"family"`
	CPU      *string `json:"cpu"`
	VCPU     int64   `json:"vcpu"`
	RAMGB    float64 `json:"ram_gb"`
	DiskGB   int64   `json:"disk_gb"`
	DiskType string  `json:"disk_type"`
	TrafficT float64 `json:"traffic_tb"`
	PortMbps int64   `json:"port_mbps"`
	Prices   struct {
		Currency string `json:"currency"`
		Hourly   string `json:"hourly"`
		Daily    string `json:"daily"`
		Monthly  string `json:"monthly"`
		Yearly   string `json:"yearly"`
	} `json:"prices"`
	Availability map[string]string `json:"availability"`
}

// GetCatalog reads the catalog. Unknown fields are ignored (the API only grows).
func (c *Client) GetCatalog(ctx context.Context) (*Catalog, error) {
	var out Catalog
	if err := c.Do(ctx, http.MethodGet, "/catalog", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
