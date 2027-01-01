package flint

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.laravel.com/urls"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/form"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

type panelRoutesKey struct{}

// RouteTarget is a named endpoint resolved for the current panel request.
// It generates links, not permissions. Check access before offering a link
// and authorize the request independently in the application.
type RouteTarget struct {
	request    *web.Request
	method     string
	path       string
	external   bool
	fetchScope string
}

// To resolves a route declared with Name, using the same parameters as
// Laravel's urls.Route. Only names registered by this panel are accepted.
// A missing route or invalid parameter produces an empty Path and URL.
func To(r *web.Request, name string, params ...any) RouteTarget {
	h, _ := r.Context().Value(panelRoutesKey{}).(*panelHandler)
	if h == nil || name == "" {
		return RouteTarget{}
	}
	route, ok := h.registry.RoutesByName[name]
	if !ok || panelweb.RouteName(route.Route) != name {
		return RouteTarget{}
	}
	link, err := urls.Route(r, name, params...)
	if err != nil {
		return RouteTarget{}
	}
	// Remove the original mount once. The request's presentation can have
	// a different base. Never pass the Laravel origin to a panel renderer.
	root := strings.TrimSuffix(urls.To(r, "/"), "/") + strings.TrimSuffix(h.config.BasePath, "/")
	path, ok := strings.CutPrefix(link, root)
	if !ok || !viewPath(path) {
		return RouteTarget{}
	}
	if route.Method == http.MethodGet {
		current := h.registry.RoutesByName[r.Route().Name]
		if current.Destination != "" && h.registry.NavByID[route.Destination].Parent == current.Destination {
			path = panelweb.CarryQuery(r, current.Route, path)
		}
	}
	return RouteTarget{request: r, method: route.Method, path: path}
}

// FetchTo resolves a named application route opted into this panel's
// FetchRoutes. It returns an empty target unless exactly one route matches
// the same-origin URL and method. Laravel still enforces Where and access
// checks when the request arrives.
func FetchTo(r *web.Request, name string, params ...any) RouteTarget {
	if r == nil || r.Request == nil || name == "" {
		return RouteTarget{}
	}
	h, _ := r.Context().Value(panelRoutesKey{}).(*panelHandler)
	if h == nil || h.fetchRoutes == nil {
		return RouteTarget{}
	}
	routes := h.fetchRoutes()
	index := slices.IndexFunc(routes, func(route fetchRoute) bool { return route.name == name })
	if index < 0 {
		return RouteTarget{}
	}
	route := routes[index]
	method := route.targetMethod()
	if method == "" {
		return RouteTarget{}
	}
	link, err := urls.Route(r, name, params...)
	if err != nil || strings.Contains(link, "#") {
		return RouteTarget{}
	}
	target, err := url.Parse(link)
	if err != nil || target.User != nil || !viewPath(target.RequestURI()) {
		return RouteTarget{}
	}
	origin, err := url.Parse(urls.To(r, "/"))
	if err != nil || target.Scheme != origin.Scheme || !strings.EqualFold(target.Host, origin.Host) {
		return RouteTarget{}
	}
	// Scope alone cannot tell which handler owns a concrete URL. Require
	// the named route itself to match, and every other route to be disjoint.
	host := r.Hostname()
	for i, candidate := range routes {
		if candidate.matches(method, host, target.Path) != (i == index) {
			return RouteTarget{}
		}
	}
	return RouteTarget{request: r, method: method, path: target.RequestURI(), external: true, fetchScope: route.scope}
}

// Path returns the panel-relative path for To or the application path for
// FetchTo, including any query string.
// Write targets are unavailable in a read-only request.
func (t RouteTarget) Path() string {
	if t.request == nil || t.method == http.MethodGet {
		return t.path
	}
	return panelweb.MutationURL(t.request.Context(), t.path)
}

// URL applies the current panel base to To targets only.
func (t RouteTarget) URL() string {
	path := t.Path()
	if t.external || path == "" {
		return path
	}
	return PanelURL(t.request, path)
}

// Action uses the route's HTTP method for a grid link or row command.
// FetchTo only supports row commands. RenderGrid rejects unresolved targets
// and application links, and omits read-only writes.
func (t RouteTarget) Action(key, label string) GridAction {
	action := GridAction{Key: key, Label: label}
	if t.external {
		if !writeMethod(t.method) {
			return action
		}
		action.resolvedPath, action.resolvedMethod, action.fetchScope = t.path, t.method, t.fetchScope
	}
	action.Path = t.path
	if t.method != http.MethodGet {
		action.Method = t.method
	}
	return action
}

// RenderForm uses the named route's HTTP method and path for the form.
func (t RouteTarget) RenderForm(f form.Form) *web.Response {
	if t.request == nil {
		return web.Abort(http.StatusInternalServerError)
	}
	return renderForm(t.request, t.method, t.path, f, t.fetchScope)
}
