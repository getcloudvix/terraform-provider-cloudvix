package acceptance

import "os"

func getenv(k string) string { return os.Getenv(k) }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
