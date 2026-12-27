// Copy this entry point to a fresh laravel/go v0.7.0 application.
package main

import (
	"log"
	"os"

	"app/bootstrap"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
	flintreact "github.com/gratiflow/flint-go-assets/react"
	flintvue "github.com/gratiflow/flint-go-assets/vue"
)

func main() {
	client := flint.Client(os.Getenv("FLINT_CLIENT"))
	assets := flintreact.FS()
	if client == flint.Vue {
		assets = flintvue.FS()
	}
	panel := flint.New(flint.Config{
		Client:   client,
		ClientFS: assets,
		BasePath: os.Getenv("FLINT_BASE_PATH"),
	}, adminauth.Module(), flint.Dashboard())
	if err := panel.Run(bootstrap.Options()); err != nil {
		log.Fatal(err)
	}
}
