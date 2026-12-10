// Package client is a small HTTP client for the Cloudvix public API (/v1).
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultURL is the public API address.
const DefaultURL = "https://api.cloudvix.com/v1"

const (
	maxBody    = 4 << 20 // responses larger than this are refused
	maxRetries = 3       // retries for 429 and 5xx on reads only
)

// Client talks to the API with one API key. The key is never logged or put in errors.
type Client struct {
	baseURL   string
	apiKey    string
	userAgent string
	http      *http.Client

	// MaxHourlyPrice, when set, is the most (euros per hour) one new server may cost; a dearer order is refused.
	MaxHourlyPrice *big.Rat
}

// SetMaxHourlyPrice parses a euro amount such as "0.05"; an empty string removes the limit.
func (c *Client) SetMaxHourlyPrice(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		c.MaxHourlyPrice = nil
		return nil
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() <= 0 {
		return errors.New("max_hourly_price must be a positive amount in euros, e.g. \"0.05\"")
	}
	c.MaxHourlyPrice = r
	return nil
}

// ExceedsMaxHourlyPrice reports whether an hourly price (a string from the API) is above the limit.
func (c *Client) ExceedsMaxHourlyPrice(price string) (bool, error) {
	if c.MaxHourlyPrice == nil {
		return false, nil
	}
	p, ok := new(big.Rat).SetString(strings.TrimSpace(price))
	if !ok {
		return false, fmt.Errorf("could not read the price %q", price)
	}
	return p.Cmp(c.MaxHourlyPrice) > 0, nil
}

// New builds a client. baseURL must be https (http is allowed only for localhost, for tests).
func New(baseURL, apiKey, version string) (*Client, error) {
	if baseURL == "" {
		baseURL = DefaultURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("api_url is not a valid address")
	}
	switch u.Scheme {
	case "https":
	case "http":
		// Plain http is only for a server on this machine (tests); the host must match exactly.
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return nil, errors.New("api_url must start with https://")
		}
	default:
		return nil, errors.New("api_url must start with https://")
	}
	if apiKey == "" {
		return nil, errors.New("an API key is required")
	}
	return &Client{
		baseURL:   baseURL,
		apiKey:    apiKey,
		userAgent: "terraform-provider-cloudvix/" + version,
		http: &http.Client{
			Timeout: 30 * time.Second,
			// The key must never follow a redirect to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// APIError is an error answer of the API ({"error":{"code","message"}}).
type APIError struct {
	Status    int
	Code      string
	Message   string
	RequestID string // lets support find the call; never contains the key
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("cloudvix API answered HTTP %d", e.Status)
	}
	msg := fmt.Sprintf("cloudvix API: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
	if e.RequestID != "" {
		msg += " (request id " + e.RequestID + ")"
	}
	return msg
}

// IsNotFound reports a 404 answer.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// Do sends one request and decodes a JSON answer into out (nil for no body).
// Reads (GET) are retried on 429 and 5xx, honouring Retry-After; writes never are.
func (c *Client) Do(ctx context.Context, method, path string, body io.Reader, headers map[string]string, out any) error {
	_, err := c.doStatus(ctx, method, path, body, headers, out)
	return err
}

// doStatus is Do that also returns the HTTP status of the successful answer.
func (c *Client) doStatus(ctx context.Context, method, path string, body io.Reader, headers map[string]string, out any) (int, error) {
	if err := checkPath(path); err != nil {
		return 0, err
	}
	var payload []byte
	if body != nil {
		b, err := io.ReadAll(io.LimitReader(body, maxBody+1))
		if err != nil {
			return 0, err
		}
		if len(b) > maxBody {
			return 0, errors.New("request body is too large")
		}
		payload = b
	}
	// Only reads, and writes that carry an Idempotency-Key (a repeat with the same key does the thing once),
	// are retried. A write without a key is never repeated.
	attempts := 1
	if method == http.MethodGet || headers["Idempotency-Key"] != "" {
		attempts += maxRetries
	}
	for i := 0; i < attempts; i++ {
		var rd io.Reader
		if payload != nil {
			rd = strings.NewReader(string(payload))
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "User-Agent") || strings.EqualFold(k, "Host") {
				return 0, errors.New("this header cannot be overridden")
			}
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			if i < attempts-1 && ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-time.After(retryAfter("", i)):
				}
				continue
			}
			return 0, fmt.Errorf("request to cloudvix failed: %w", scrub(err, c.apiKey))
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		resp.Body.Close()
		if rerr != nil {
			return 0, rerr
		}
		if len(data) > maxBody {
			return 0, errors.New("cloudvix answered with a body that is too large")
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || len(data) == 0 {
				return resp.StatusCode, nil
			}
			return resp.StatusCode, json.Unmarshal(data, out)
		}
		apiErr := parseError(resp.StatusCode, data)
		apiErr.RequestID = requestID(resp.Header)
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if !retryable || i == attempts-1 {
			return 0, apiErr
		}
		wait := retryAfter(resp.Header.Get("Retry-After"), i)
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(wait):
		}
	}
	return 0, errors.New("unreachable")
}

func parseError(status int, data []byte) *APIError {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &e)
	msg := e.Error.Message
	if len(msg) > 500 {
		msg = msg[:500]
	}
	return &APIError{Status: status, Code: e.Error.Code, Message: msg}
}

// RetryBackoffBase is the first backoff when the API gives no Retry-After (tests shorten it).
var RetryBackoffBase = time.Second

// retryAfter honours Retry-After (seconds, at most 60) and otherwise backs off 1s, 2s, 4s.
func retryAfter(h string, attempt int) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && n >= 0 {
		if n > 60 {
			n = 60
		}
		return time.Duration(n) * time.Second
	}
	return time.Duration(1<<attempt) * RetryBackoffBase
}

func scrub(err error, key string) error {
	if key != "" && strings.Contains(err.Error(), key) {
		return errors.New(strings.ReplaceAll(err.Error(), key, "[redacted]"))
	}
	return err
}

func requestID(h http.Header) string {
	id := h.Get("X-Request-Id")
	if id == "" {
		id = h.Get("X-Vercel-Id")
	}
	if len(id) > 100 {
		id = id[:100]
	}
	return id
}

// checkPath refuses paths with dot segments or encoded slashes, so an id typed by a user (for example in
// `terraform import`) can never point at another endpoint.
func checkPath(p string) error {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || strings.Contains(strings.ToLower(seg), "%2f") || strings.Contains(seg, "\\") {
			return errors.New("invalid id in request path")
		}
	}
	return nil
}
