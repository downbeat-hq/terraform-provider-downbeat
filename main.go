// Command terraform-provider-downbeat is the Terraform and OpenTofu provider
// for Downbeat, the hosted monitor for scheduled jobs.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/downbeat-hq/terraform-provider-downbeat/internal/provider"
)

// Docs are generated from the schema and examples/.
//go:generate go tool tfplugindocs generate --provider-name downbeat

// version is set by the release build.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "run the provider with support for debuggers like delve")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/downbeat-hq/downbeat",
		Debug:   debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
