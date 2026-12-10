package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNewRequiresHTTPSAndKey(t *testing.T) {
	if _, err := New("http://example.com/v1", "k", "t"); err == nil {
		t.Fatal("plain http to a remote host must be refused")
	}
	if _, err := New("", "", "t"); err == nil {
		t.Fatal("an empty key must be refused")
	}
	if _, err := New("", "k", "t"); err != nil {
		t.Fatal(err)
	}
}

func TestNewRejectsLookalikeAndOddAddresses(t *testing.T) {
	for _, u := range []string{
		"http://localhost.evil.com/v1", "http://127.0.0.1.evil.com/v1", "http://localhost@evil.com/v1",
		"ftp://api.cloudvix.com/v1", "https://u:p@api.cloudvix.com/v1", "https://api.cloudvix.com/v1?x=1", "https:///v1", "api.cloudvix.com",
	} {
		if _, err := New(u, "k", "t"); err == nil {
			t.Errorf("%q must be refused", u)
		}
	}
	for _, u := range []string{"https://api.cloudvix.com/v1", "http://localhost:8080/v1", "http://127.0.0.1:9/v1", "http://[::1]:9/v1"} {
		if _, err := New(u, "k", "t"); err != nil {
			t.Errorf("%q must be accepted: %v", u, err)
		}
	}
}

func TestCallerCannotOverrideAuthorization(t *testing.T) {
	c, _ := New("http://127.0.0.1:1", "k", "t")
	if err := c.Do(context.Background(), http.MethodGet, "/x", nil, map[string]string{"authorization": "Bearer other"}, nil); err == nil {
		t.Fatal("overriding Authorization must be refused")
	}
}

func TestOversizeRequestBodyIsRefused(t *testing.T) {
	c, _ := New("http://127.0.0.1:1", "k", "t")
	if err := c.Do(context.Background(), http.MethodPost, "/x", strings.NewReader(strings.Repeat("a", maxBody+10)), nil, nil); err == nil {
		t.Fatal("oversize body must be refused")
	}
}

func TestGetCatalogSendsKeyAndUserAgent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cvx_test" {
			t.Errorf("missing bearer key")
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "terraform-provider-cloudvix/") {
			t.Errorf("bad user agent %q", r.Header.Get("User-Agent"))
		}
		_, _ = w.Write([]byte(`{"locations":[{"code":"DE","country":"Germany","city":"Frankfurt","provisioning":{"typical_minutes":3,"slow_after_minutes":15,"measured":true}}],"images":[],"plans":[{"code":"cvx-core-2","plan_name":"Core 2","plan_line":null,"family":"core","cpu":null,"vcpu":2,"ram_gb":4,"disk_gb":40,"disk_type":"nvme","traffic_tb":2,"port_mbps":1000,"prices":{"currency":"EUR","hourly":"0.01","daily":"0.2","monthly":"5","yearly":"50"},"availability":{"DE":"available"},"future_field":1}],"api_billing":["hourly","daily"]}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "cvx_test", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := c.GetCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cat.Locations[0].Code != "DE" || cat.Plans[0].VCPU != 2 || cat.Plans[0].Availability["DE"] != "available" {
		t.Fatalf("unexpected catalog %+v", cat)
	}
}

func TestErrorShapeAndNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"No such server."}}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "k", "t")
	err := c.Do(context.Background(), http.MethodGet, "/servers/x", nil, nil, nil)
	if !IsNotFound(err) || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("got %v", err)
	}
}

func TestReadsRetryOn429ButWritesDoNot(t *testing.T) {
	var gets, posts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if atomic.AddInt32(&gets, 1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(429)
				_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"slow down"}}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
			return
		}
		atomic.AddInt32(&posts, 1)
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"slow down"}}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "k", "t")
	if err := c.Do(context.Background(), http.MethodGet, "/catalog", nil, nil, nil); err != nil || gets != 2 {
		t.Fatalf("read should retry once: err=%v gets=%d", err, gets)
	}
	if err := c.Do(context.Background(), http.MethodPost, "/servers", strings.NewReader("{}"), nil, nil); err == nil || posts != 1 {
		t.Fatalf("write must not be retried: err=%v posts=%d", err, posts)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect target must not be called (key would leak)")
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "k", "t")
	if err := c.Do(context.Background(), http.MethodGet, "/catalog", nil, nil, nil); err == nil {
		t.Fatal("a redirect must be an error")
	}
}

func TestWritesWithIdempotencyKeyAreRetried(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"error":{"code":"catalog_unavailable","message":"retry"}}`))
			return
		}
		if r.Header.Get("Idempotency-Key") != "k1" {
			t.Errorf("the same key must be sent again")
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "k", "t")
	if err := c.Do(context.Background(), http.MethodPost, "/servers", strings.NewReader("{}"), map[string]string{"Idempotency-Key": "k1"}, nil); err != nil || n != 2 {
		t.Fatalf("err=%v calls=%d", err, n)
	}
}

func TestPathsWithDotSegmentsAreRefused(t *testing.T) {
	c, _ := New("http://127.0.0.1:1", "k", "t")
	for _, id := range []string{"..", "."} {
		_, err := c.GetServer(context.Background(), id, 0)
		if err == nil || !strings.Contains(err.Error(), "invalid id") {
			t.Errorf("id %q must be refused before any request: %v", id, err)
		}
	}
	// other odd ids are escaped into one path segment, so they can only name a (missing) object
	if got := "/servers/" + url.PathEscape("a/../b"); strings.Contains(got[len("/servers/"):], "/") {
		t.Errorf("slashes must be escaped: %s", got)
	}
}
