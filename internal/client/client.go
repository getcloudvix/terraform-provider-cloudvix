// Package client is a small HTTP client for the Cloudvix public API (/v1).
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("cloudvix API answered HTTP %d", e.Status)
	}
	return fmt.Sprintf("cloudvix API: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
}

// IsNotFound reports a 404 answer.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// Do sends one request and decodes a JSON answer into out (nil for no body).
// Reads (GET) are retried on 429 and 5xx, honouring Retry-After; writes never are.
func (c *Client) Do(ctx context.Context, method, path string, body io.Reader, headers map[string]string, out any) error {
	var payload []byte
	if body != nil {
		b, err := io.ReadAll(io.LimitReader(body, maxBody+1))
		if err != nil {
			return err
		}
		if len(b) > maxBody {
			return errors.New("request body is too large")
		}
		payload = b
	}
	attempts := 1
	if method == http.MethodGet {
		attempts += maxRetries
	}
	for i := 0; i < attempts; i++ {
		var rd io.Reader
		if payload != nil {
			rd = strings.NewReader(string(payload))
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "User-Agent") || strings.EqualFold(k, "Host") {
				return errors.New("this header cannot be overridden")
			}
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return fmt.Errorf("request to cloudvix failed: %w", scrub(err, c.apiKey))
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		if len(data) > maxBody {
			return errors.New("cloudvix answered with a body that is too large")
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || len(data) == 0 {
				return nil
			}
			return json.Unmarshal(data, out)
		}
		apiErr := parseError(resp.StatusCode, data)
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if !retryable || i == attempts-1 {
			return apiErr
		}
		wait := retryAfter(resp.Header.Get("Retry-After"), i)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return errors.New("unreachable")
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

// retryAfter honours Retry-After (seconds, at most 60) and otherwise backs off 1s, 2s, 4s.
func retryAfter(h string, attempt int) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && n >= 0 {
		if n > 60 {
			n = 60
		}
		return time.Duration(n) * time.Second
	}
	return time.Duration(1<<attempt) * time.Second
}

func scrub(err error, key string) error {
	if key != "" && strings.Contains(err.Error(), key) {
		return errors.New(strings.ReplaceAll(err.Error(), key, "[redacted]"))
	}
	return err
}
