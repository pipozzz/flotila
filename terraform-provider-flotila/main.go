// Command terraform-provider-flotila is the Terraform provider for flotila.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/pipozzz/flotila/terraform-provider-flotila/internal/provider"
)

//go:generate go tool tfplugindocs generate --provider-name flotila --tf-version 1.17.3

var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run with support for debuggers")
	flag.Parse()
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/pipozzz/flotila",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
