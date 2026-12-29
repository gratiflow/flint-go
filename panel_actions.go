package flint

import (
	"context"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelactions"
	"github.com/gratiflow/flint-go/resource"
)

// PanelActionURL returns the mutation URL for a registered panel action, or
// an empty string in read-only role preview.
func PanelActionURL(ctx context.Context, key string) string {
	return panelactions.URL(ctx, key)
}

func compilePanelActions(modules []Module) error {
	return panelactions.Compile(modules)
}

// PanelActionForm builds a standalone command form for an authorized custom page.
// It returns nil for a command without inputs. The host controls page visibility.
func PanelActionForm(action PanelAction) (*resource.ActionForm, error) {
	input, err := laravelmodel.CompileMapActionFields(action.Fields, false)
	if err != nil {
		return nil, err
	}
	return input.Form(), nil
}
