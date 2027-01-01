// The command terraform-provider-filefeed is the FileFeed provider for Terraform
// and OpenTofu. Terraform starts it, a person does not.
package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/filefeed/terraform-provider-filefeed/internal/provider"
)

// version is set by the release build.
var version = "dev"

func main() {
	debug := flag.Bool("debug", false, "run the provider so that a debugger can attach")
	flag.Parse()

	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/filefeed/filefeed",
		Debug:   *debug,
	})
	if err != nil {
		log.Fatal(err)
	}
}
