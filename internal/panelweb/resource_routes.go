package panelweb

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

// ResourceRoutes selectively overrides panel-relative CRUD routes. Empty fields
// retain the generated path, method and handler. Record paths use one {id}.
type ResourceRoutes struct {
	List, Show, CreateForm, EditForm Route
	Create, Update, Delete           Route
}

// RouteTargets compiles the table, form, redirect and shortcut paths together.
func RouteTargets(v ResourceRoutes, key string) laravelmodel.PanelTargets {
	base := "/" + key
	return laravelmodel.PanelTargets{
		CustomList: v.List.Handler != nil,
		CustomShow: v.Show.Path != "" || v.Show.Handler != nil || v.Show.Method != "" ||
			v.Show.Permission != "" || v.Show.Feature != "" || v.Show.Authorize != nil || len(v.Show.Middleware) > 0,
		List:         cmp.Or(v.List.Path, base),
		CreateForm:   cmp.Or(v.CreateForm.Path, base+"/create"),
		EditForm:     cmp.Or(v.EditForm.Path, base+"/{id}/edit"),
		Show:         cmp.Or(v.Show.Path, base+"/{id}/view"),
		Create:       cmp.Or(v.Create.Path, base),
		Update:       cmp.Or(v.Update.Path, base+"/{id}"),
		Delete:       cmp.Or(v.Delete.Path, base+"/{id}"),
		CreateMethod: cmp.Or(v.Create.Method, http.MethodPost),
		UpdateMethod: cmp.Or(v.Update.Method, http.MethodPatch),
		DeleteMethod: cmp.Or(v.Delete.Method, http.MethodDelete),
	}
}

// BindResourceHandler preserves the host's route configuration. Only built-in
// page handlers opt into the restricted view by default.
func BindResourceHandler(r Route, handler web.Handler, page bool) Route {
	if r.Handler == nil {
		r.Handler = handler
		r.ReadOnlyView = page
	}
	return r
}

// CollectionCommand requires current admission and list membership on POST.
func CollectionCommand(route, list Route) Route {
	route.collectionCommand = true
	return WithResourceListAccess(route, list)
}

func IsCollectionCommand(route Route) bool { return route.collectionCommand }

// WithResourceListAccess protects a direct view which renders the entire list.
// Both routes must admit the request before either data handler can run.
func WithResourceListAccess(show, list Route) Route {
	show.ReadOnlyView = show.ReadOnlyView && (list.Handler == nil || list.ReadOnlyView)
	show.Middleware = slices.Concat(list.Middleware, show.Middleware)
	return show.Policy(func(r *web.Request) error {
		if !featuregate.Active(r.Context(), list.Feature) {
			return resource.ErrNotFound
		}
		return CheckRouteAccess(r, list)
	})
}

// ResourceDocumentAvailable checks the registered template before inserting IDs.
func ResourceDocumentAvailable(r *web.Request, template string) bool {
	allow := CurrentPresentation(r.Context()).Document
	return allow == nil || allow(template)
}

// ResourceDetailRoute applies the same admission checks to the delayed
// projection as to the document, without copying its name or navigation.
func ResourceDetailRoute(show Route, path string, handler web.Handler) Route {
	return Route{
		Method: http.MethodGet, Path: path, Handler: handler,
		ReadOnlyView: show.Handler == nil || show.ReadOnlyView,
		Authorize:    show.Authorize, Permission: show.Permission, Feature: show.Feature,
		additional: show.additional, requiresPermission: show.requiresPermission,
		Middleware: show.Middleware, prepare: show.prepare,
	}
}

// ResourceTargets returns the routing data for an installed model.
func ResourceTargets(source laravelmodel.Compiled, key string) laravelmodel.PanelTargets {
	if s, ok := source.(interface {
		PanelTargets() laravelmodel.PanelTargets
	}); ok {
		if t := s.PanelTargets(); t.List != "" {
			return t
		}
	}
	return RouteTargets(ResourceRoutes{}, key)
}

// ResourceURL resolves one already validated panel path using the current mount.
func ResourceURL(r *web.Request, path, id string) string {
	return URL(BasePath(r.Context()), strings.Replace(path, "{id}", url.PathEscape(id), 1))
}

// CheckResourceRoute rejects a route that cannot be used by the built-in client.
func CheckResourceRoute(route Route, record bool, methods ...string) error {
	path := route.Path
	if record {
		if !strings.Contains(path+"/", "/{id}/") {
			return fmt.Errorf("record path %q requires an {id} segment", path)
		}
		path = strings.Replace(path, "{id}", "id", 1)
	}
	if path == "/" || !ValidBasePath(path) {
		return fmt.Errorf("invalid resource path %q", route.Path)
	}
	if slices.Contains(methods, route.Method) {
		return nil
	}
	return fmt.Errorf("invalid method %q for resource path %q", route.Method, route.Path)
}
