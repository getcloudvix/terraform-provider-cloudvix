package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/getcloudvix/terraform-provider-cloudvix/internal/provider"
)

// version is set by GoReleaser at release time.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/getcloudvix/cloudvix",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err.Error())
	}
}
