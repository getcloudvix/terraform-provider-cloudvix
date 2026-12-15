package acceptance

import (
	"os"
	"testing"
)

func getenv(k string) string { return os.Getenv(k) }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func TestCheckTargetURL(t *testing.T) {
	t.Setenv("CLOUDVIX_ACC_ALLOWED_HOST", "test.example.com")
	for _, ok := range []string{"http://127.0.0.1:8787/api/v1", "https://test.example.com/api/v1"} {
		if err := checkTargetURL(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"https://api.cloudvix.com/v1", "https://example.invalid/api/v1", "https://test.example.com.evil.example/", "", "https://evil.example@127.0.0.2/"} {
		if err := checkTargetURL(bad); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
}
