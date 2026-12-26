package flint

import (
	"context"

	"github.com/gratiflow/flint-go/internal/panelactions"
)

// PanelActionURL returns the mutation URL for a registered panel action, or
// an empty string in read-only role preview.
func PanelActionURL(ctx context.Context, key string) string {
	return panelactions.URL(ctx, key)
}

func compilePanelActions(modules []Module) error {
	return panelactions.Compile(modules)
}
