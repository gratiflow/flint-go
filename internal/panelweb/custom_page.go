package panelweb

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"

	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const customPageProp = "page"

type pageMetadata struct {
	Titles      map[string]string `json:"titles,omitempty"`
	Tooltip     string            `json:"tooltip,omitempty"`
	Title       string            `json:"title"`
	SourceTitle string            `json:"sourceTitle,omitempty"`
	Back        *NavigationItem   `json:"back,omitempty"`
}

// PageOptions declares an application screen and its optional API. ID names
// both the module and the navigation destination. All paths are panel-relative.
type PageOptions struct {
	Tooltip    string
	ID         string
	Path       string
	Title      string
	Titles     map[string]string
	Component  string
	Icon       string
	Parent     string
	Hidden     bool
	Order      int
	Permission string
	Authorize  func(*web.Request) error
	// Widgets renders independent content on this page. Leave Component empty
	// for Flint's built-in client or supply a custom page to override the layout.
	Widgets []DashboardWidget
	// HeaderActions places selection-free resource commands above the content.
	HeaderActions []DashboardWidget
	// Load supplies the data prop. Return only data the viewer may see.
	// An absent loader supplies null and makes no application query.
	Load func(*web.Request) (any, error)
	// API handlers inherit Permission and Authorize on the actual API request.
	// Their own permissions and policies can further restrict each action.
	API []Route
}

// Load adapts a typed loader func(*web.Request) (T, error) to [PageOptions].Load.
func Load[T any](fn func(*web.Request) (T, error)) func(*web.Request) (any, error) {
	if fn == nil {
		return nil
	}
	return func(r *web.Request) (any, error) {
		return fn(r)
	}
}

// PageWith registers one Inertia screen with a strongly typed loader func(*web.Request) (T, error).
func PageWith[T any](options PageOptions, load func(*web.Request) (T, error)) Module {
	options.Load = Load(load)
	return Page(options)
}

// Page registers one Inertia screen, with no CRUD or model dependencies.
// Use Module with Route.WithNavigation directly for custom response handling.
func Page(options PageOptions) Module {
	options.Titles = maps.Clone(options.Titles)
	hasBlocks := len(options.Widgets)+len(options.HeaderActions) != 0
	builtin := hasBlocks && options.Component == ""
	if builtin {
		options.Component = WidgetPageComponent
	}
	document := Route{
		Method: http.MethodGet, Path: options.Path, Page: options.Component,
		Permission: options.Permission, Authorize: options.Authorize, Handler: options.render,
	}
	routes := make([]Route, 1, 1+len(options.API))
	routes[0] = document.WithNavigation(Navigation{
		ID: options.ID, Title: options.Title, Titles: options.Titles, Tooltip: options.Tooltip,
		Parent: options.Parent, Hidden: options.Hidden, Order: options.Order, Icon: options.Icon,
	})
	for _, endpoint := range options.API {
		authorize := endpoint.Authorize
		endpoint.Authorize = func(r *web.Request) error {
			if err := CheckAccess(r, document.Permission, document.Authorize); err != nil {
				return err
			}
			if authorize != nil {
				return authorize(r)
			}
			return nil
		}
		routes = append(routes, APIRoute(endpoint))
	}
	module := Module{
		ID: options.ID, Routes: routes,
		Validate: func() error {
			if !builtin && (strings.TrimSpace(options.Component) == "" || strings.HasPrefix(options.Component, "Flint/")) {
				return fmt.Errorf("invalid or reserved custom component %q", options.Component)
			}
			for _, endpoint := range routes[1:] {
				if endpoint.Handler == nil || endpoint.Page != "" || endpoint.Destination != "" ||
					RouteNavigation(endpoint) != nil || endpoint.ReadOnlyView {
					return fmt.Errorf("page API route %q requires a handler without page, navigation or preview metadata", endpoint.Path)
				}
			}
			return nil
		},
	}
	if hasBlocks {
		module.Pages = []string{WidgetPageComponent}
		SetModuleFeature(&module, WidgetPage{
			Widgets:       cloneDashboardWidgets(options.Widgets),
			HeaderActions: cloneDashboardWidgets(options.HeaderActions),
		})
	}
	return module
}

func (options PageOptions) render(r *web.Request) *web.Response {
	var data any
	if options.Load != nil {
		var err error
		data, err = options.Load(r)
		switch {
		case errors.Is(err, rbac.ErrUnavailable):
			return web.Abort(http.StatusServiceUnavailable)
		case errors.Is(err, resource.ErrNotFound):
			return web.Abort(http.StatusNotFound)
		case accesscheck.IsPolicyDenial(err):
			return web.Abort(http.StatusForbidden)
		case err != nil:
			return web.Fail(err)
		}
	}
	meta := pageMetadata{Tooltip: options.Tooltip}
	meta.Title, meta.Titles, meta.SourceTitle = DisplayLabels(r.Context(), options.Title, options.Titles, "flint.nav."+options.ID)
	if back := NavigationBack(r); back.URL != "" {
		meta.Back = &back
	}
	return inertia.Render(options.Component, inertia.Props{customPageProp: meta, "data": data})
}
