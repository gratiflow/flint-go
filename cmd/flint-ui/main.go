// Command flint-ui prepares the client SDK before the Laravel host starts.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"

	_ "github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/internal/commands"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func main() {
	client := flag.String("client", string(panelweb.React), "Flint client: react or vue")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := commands.PrepareUIDefault(ctx, panelweb.Client(*client))
	stop()
	if err != nil {
		slog.Error("prepare Flint UI", "error", err)
		os.Exit(1)
	}
}
