package bootstrap

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/adminauth"
)

// Set FLINT_CONFIRMATION_WINDOW=15m to opt in. Keep the choice of sensitive
// commands here, alongside the application's own resources and handlers.
func withRecentConfirmation(env *config.Env, modules []flint.Module) []flint.Module {
	raw := env.String("FLINT_CONFIRMATION_WINDOW", "")
	if raw == "" {
		return modules
	}
	within, err := time.ParseDuration(raw)
	setting, guard := adminauth.RecentConfirmation(within)
	if err != nil || within <= 0 {
		setting.Validate = func() error {
			return errors.New("FLINT_CONFIRMATION_WINDOW must be a positive Go duration")
		}
	}
	// Safe preview reads must pass through unchanged. Flint still controls
	// which GET routes can be projected into a read-only role preview.
	selected := flint.AllowInPreview(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		if sensitiveRoute(r) {
			return guard.Handle(r, next)
		}
		return next(r)
	}))
	modules = slices.Clone(modules)
	for i := range modules {
		m := &modules[i]
		switch m.ID {
		case "flint.access", "flint.crud", "flint.operations":
			// These modules also register routes at compile time.
			m.Middleware = append(slices.Clip(m.Middleware), selected)
		case "starter.ui-gallery":
			m.Routes = slices.Clone(m.Routes)
			for j, route := range m.Routes {
				if route.Method == http.MethodPost && route.Path == galleryPath+"/stock/apply" {
					m.Routes[j] = route.WithMiddleware(guard)
				}
			}
		}
	}
	return append(modules, setting)
}

func sensitiveRoute(r *web.Request) bool {
	const orders = "/" + demoOrdersKey
	uri := r.Route().URI
	switch r.Method {
	case http.MethodDelete:
		return uri == flint.PanelURL(r, "/access/administrators/{administrator}")
	case http.MethodGet, http.MethodHead:
		// The operation ID does not disclose its resource. Protect all result
		// downloads and leave ownership, scope and file checks in the handler.
		return uri == flint.PanelURL(r, "/operations/{id}/download")
	case http.MethodPost:
		switch uri {
		case flint.PanelURL(r, "/access"), // roles, permissions and assignments
			flint.PanelURL(r, orders+"/export"), flint.PanelURL(r, orders+"/export/queue"):
			return true
		case flint.PanelURL(r, orders+"/{id}/actions/{action}"),
			flint.PanelURL(r, orders+"/bulk-actions/{action}"):
			return r.PathValue("action") == "cancel"
		case flint.PanelURL(r, orders+"/collection-actions/{action}"):
			return r.PathValue("action") == "manifest"
		// Concrete registrations set PathValue inside the handler, after middleware.
		case flint.PanelURL(r, orders+"/bulk-actions/cancel"),
			flint.PanelURL(r, orders+"/collection-actions/manifest"):
			return true
		}
	}
	return false
}
