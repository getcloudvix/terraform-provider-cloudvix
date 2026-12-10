// Package acceptance holds the end-to-end tests that run the provider against a real Cloudvix API (the DEV console).
// They only run with TF_ACC=1 and CLOUDVIX_API_KEY (+ CLOUDVIX_API_URL); in the repository CI they are skipped.
// The key must be a throwaway key; the console's terraform-acceptance workflow makes and revokes one per run.
// Every resource is named tf-acc-* and is destroyed by the test itself.
package acceptance

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"golang.org/x/crypto/ssh"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/provider"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"cloudvix": providerserver.NewProtocol6WithError(provider.New("acc")()),
}

func preCheck(t *testing.T) {
	t.Helper()
	// Both are read by the provider itself; refuse to run against the default (production) API URL.
	for _, v := range []string{"CLOUDVIX_API_KEY", "CLOUDVIX_API_URL"} {
		if getenv(v) == "" {
			t.Fatalf("%s must be set for acceptance tests (they never default to the production API)", v)
		}
	}
	if err := checkTargetURL(getenv("CLOUDVIX_API_URL")); err != nil {
		t.Fatal(err)
	}
}

// checkTargetURL only allows a loopback address (the CI dev proxy) or the DEV console; never production.
func checkTargetURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("CLOUDVIX_API_URL is not a URL")
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1", "console-dev.cloudvix.com":
		return nil
	}
	return fmt.Errorf("acceptance tests refuse to run against %q: only loopback or console-dev.cloudvix.com", u.Hostname())
}

func randName(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func newPublicKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(ssh.MarshalAuthorizedKey(sp))
}

func TestAccSSHKey(t *testing.T) {
	name := randName("tf-acc-key-")
	pubKey := newPublicKey(t)
	cfg := func(n string) string {
		return fmt.Sprintf(`
provider "cloudvix" {}
resource "cloudvix_ssh_key" "t" {
  name       = %q
  public_key = %q
}
data "cloudvix_ssh_key" "t" {
  id = cloudvix_ssh_key.t.id
}
`, n, pubKey)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: cfg(name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cloudvix_ssh_key.t", "name", name),
					resource.TestCheckResourceAttrSet("cloudvix_ssh_key.t", "fingerprint"),
					resource.TestCheckResourceAttrPair("data.cloudvix_ssh_key.t", "fingerprint", "cloudvix_ssh_key.t", "fingerprint"),
				),
			},
			// The API never returns the key text, only the fingerprint, so public_key stays as configured after an import.
			{ResourceName: "cloudvix_ssh_key.t", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"public_key"}},
		},
	})
}

// One server (cheapest plan, hourly): create, power off and on, import; everything is destroyed at the end.
// A snapshot is added only with CLOUDVIX_ACC_SNAPSHOT=1: on DEV a snapshot can take longer than 30 minutes, which
// made the whole run hang (first run, 10 Dec 2026), so it is opt-in and has its own long timeout.
func TestAccServer(t *testing.T) {
	runServerTest(t, false)
}

func TestAccServerWithSnapshot(t *testing.T) {
	if getenv("CLOUDVIX_ACC_SNAPSHOT") != "1" {
		t.Skip("set CLOUDVIX_ACC_SNAPSHOT=1 to run the (slow) snapshot test")
	}
	runServerTest(t, true)
}

func runServerTest(t *testing.T, withSnapshot bool) {
	key := randName("tf-acc-key-")
	srv := randName("tf-acc-srv-")
	pubKey := newPublicKey(t)
	snap := ""
	if withSnapshot {
		snap = `resource "cloudvix_snapshot" "t" {
  server_id              = cloudvix_server.t.id
  name                   = "tf-acc-snap"
  create_timeout_minutes = 90
}
`
	}
	cfg := func(power string) string {
		return fmt.Sprintf(`
provider "cloudvix" {
  max_hourly_price = "0.10"
}
resource "cloudvix_ssh_key" "t" {
  name       = %q
  public_key = %q
}
resource "cloudvix_server" "t" {
  name        = %q
  location    = %q
  image       = %q
  plan        = %q
  ssh_key_id  = cloudvix_ssh_key.t.id
  power_state = %q
}
%s`, key, pubKey, srv, envOr("CLOUDVIX_ACC_LOCATION", "DE"), envOr("CLOUDVIX_ACC_IMAGE", "ubuntu-24.04"), envOr("CLOUDVIX_ACC_PLAN", "cvx-core-2"), power, snap)
	}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: cfg("running"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cloudvix_server.t", "name", srv),
					resource.TestCheckResourceAttr("cloudvix_server.t", "power_state", "running"),
					resource.TestCheckResourceAttrSet("cloudvix_server.t", "ipv4"),
				),
			},
			{Config: cfg("stopped"), Check: resource.TestCheckResourceAttr("cloudvix_server.t", "power_state", "stopped")},
			{Config: cfg("running"), Check: resource.TestCheckResourceAttr("cloudvix_server.t", "power_state", "running")},
			{ResourceName: "cloudvix_server.t", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"user_data", "create_timeout_minutes", "power_state"}},
		},
	})
}
