package flint

import (
	"context"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/modules/typedsettings"
)

// ErrSettingsConflict indicates that a typed settings document was modified concurrently.
var ErrSettingsConflict = typedsettings.ErrConflict

// TypedSettingsConfig configures a declarative typed settings page under SettingProject.
// Provide either Load/Save callbacks or a StorageKey backed by Flint's built-in
// revisioned JSON settings table.
type TypedSettingsConfig[Obj any] struct {
	ID          string
	Path        string
	Title       string
	Titles      map[string]string
	Description string
	Order       int
	Permission  string
	Authorize   func(*web.Request) error
	Fields      []Field
	// StorageKey selects Flint's built-in revisioned JSON table when Load/Save are omitted.
	StorageKey string
	// Defaults returns initial values when StorageKey has not been saved yet.
	Defaults func() Obj
	Load     func(context.Context) (Obj, int64, error)
	Save     func(context.Context, Obj, int64) (int64, error)
}

// TypedSettingsPage creates a module that registers a typed project settings page
// reusing Flint's standard field renderers (including Password with keep-on-blank)
// and optimistic revision checks.
func TypedSettingsPage[Obj any](cfg TypedSettingsConfig[Obj]) Module {
	return typedsettings.Module(typedsettings.Options[Obj]{
		ID:          cfg.ID,
		Path:        cfg.Path,
		Title:       cfg.Title,
		Titles:      cfg.Titles,
		Description: cfg.Description,
		Order:       cfg.Order,
		Permission:  cfg.Permission,
		Authorize:   cfg.Authorize,
		Fields:      cfg.Fields,
		StorageKey:  cfg.StorageKey,
		Defaults:    cfg.Defaults,
		Load:        cfg.Load,
		Save:        cfg.Save,
	})
}
