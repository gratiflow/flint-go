package flint

import (
	"encoding/json/v2"
	"net/http"
	"slices"
	"strings"
	"sync"

	laravel "go.laravel.com"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/adminauth"
	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// FetchRouteOption configures access from panelFetch to an application route.
type FetchRouteOption struct{ siteSession bool }

// WithSiteSession allows the browser to use the site's session on this route
// even when Flint has an independent login. The site may have a different user.
func WithSiteSession() FetchRouteOption { return FetchRouteOption{siteSession: true} }

// FetchRoutes opts an application route or group into the panelFetch SDK.
// Attach it with Laravel's Middleware. It does not authenticate a user, grant
// a permission, or replace the route's own middleware.
func (p *Panel) FetchRoutes(options ...FetchRouteOption) web.Middleware {
	return fetchGrant{panel: p, site: slices.Contains(options, WithSiteSession())}
}

const (
	fetchHeader     = "X-Flint-Fetch"
	panelFetchScope = "panel"
)

type fetchGrant struct {
	panel *Panel
	site  bool
}

// Laravel applies Without before ForRoute. Resolve the effective grant from
// the actual stack, including the panel that installed the boundary.
func (g fetchGrant) ForRoute(stack web.Stack) web.Middleware {
	for _, item := range stack {
		if owner, ok := item.(fetchBoundary); ok && owner.panel != g.panel {
			return web.MiddlewareFunc(denyFetch)
		}
	}
	if g.site {
		return web.MiddlewareFunc(g.withSite)
	}
	return web.MiddlewareFunc(g.Handle)
}

func (g fetchGrant) Handle(r *web.Request, next web.Next) *web.Response {
	return g.check(r, next, "host")
}

func (g fetchGrant) withSite(r *web.Request, next web.Next) *web.Response {
	return g.check(r, next, "site")
}

func (g fetchGrant) check(r *web.Request, next web.Next, scope string) *web.Response {
	if request := r.Header.Get(fetchHeader); request != "" && (request != scope || From(r) != g.panel) {
		return web.Abort(http.StatusForbidden)
	}
	return next(r)
}

func denyFetch(r *web.Request, next web.Next) *web.Response {
	if r.Header.Get(fetchHeader) != "" {
		return web.Abort(http.StatusForbidden)
	}
	return next(r)
}

// URL patterns in a document are only a client-side boundary. Laravel makes
// the definitive choice, including Where constraints and fallback routes.
// Check it before starting a site session or executing application middleware.
type fetchBoundary struct{ panel *Panel }

func (b fetchBoundary) Handle(r *web.Request, next web.Next) *web.Response {
	if scope := r.Header.Get(fetchHeader); scope != "" && scope != b.panel.fetchScope(r.Route()) {
		return web.Abort(http.StatusForbidden)
	}
	return next(r)
}

func (p *Panel) registerFetchBoundary(registrar *laravel.Registrar) {
	registrar.Middleware(func(m *laravel.Middleware) {
		// Laravel may translate POST form method overrides before dispatch.
		// Check the method chosen by the SDK even on bare application routes.
		m.Global.Append(web.MiddlewareFunc(checkFetchMethod))
		m.Web.Prepend(fetchBoundary{p})
		m.API.Prepend(fetchBoundary{p})
	})
}

func checkFetchMethod(r *web.Request, next web.Next) *web.Response {
	if original := r.Header.Get("X-Flint-Fetch-Method"); r.Header.Get(fetchHeader) != "" && original != r.Method {
		return web.Abort(http.StatusForbidden)
	}
	return next(r)
}

// Use Laravel's middleware identities, including its treatment of method
// values. The effective stack already accounts for nested groups and Without.
func fetchMiddlewareName(m web.Middleware) string {
	return web.Stack{m}.Names()[0]
}

var (
	panelMiddlewareName   = fetchMiddlewareName(web.MiddlewareFunc((*panelHandler)(nil).withTablePrefix))
	sessionMiddlewareName = fetchMiddlewareName(web.MiddlewareFunc(adminauth.Service{}.SessionMiddleware))
	hostGrantName         = fetchMiddlewareName(web.MiddlewareFunc(fetchGrant{}.Handle))
	siteGrantName         = fetchMiddlewareName(web.MiddlewareFunc(fetchGrant{}.withSite))
	boundaryName          = fetchMiddlewareName(fetchBoundary{})
	deniedGrantName       = fetchMiddlewareName(web.MiddlewareFunc(denyFetch))
)

func (p *Panel) fetchScope(route web.Route) string {
	if strings.HasSuffix(route.URI, "/{fallback...}") || slices.Contains(route.Middleware, deniedGrantName) {
		return ""
	}
	var scope string
	for _, name := range route.Middleware {
		var grant string
		switch name {
		case panelMiddlewareName:
			grant = panelFetchScope
		case sessionMiddlewareName:
			// Private upload channels use Laravel's bare router with Flint's
			// independent session. Other session-backed routes stay private.
			if !p.config.independentAuth || route.URI != p.URL("/broadcasting/auth") ||
				len(route.Methods) != 1 || route.Methods[0] != http.MethodPost {
				continue
			}
			grant = panelFetchScope
		case hostGrantName:
			grant = "host"
		case siteGrantName:
			grant = "site"
		default:
			continue
		}
		if scope != "" && scope != grant {
			return ""
		}
		scope = grant
	}
	return scope
}

type fetchRoute struct {
	name string
	rule [4]string // scope, methods, path, domain
}

// Registration may continue after the panel is mounted. Snapshot the native
// table once, on first document render, without caching an operator's grants.
func (p *Panel) projectFetchRoutes(router *routing.Router) func() []fetchRoute {
	return sync.OnceValue(func() []fetchRoute {
		var rules []fetchRoute
		var denied []web.Route
		for _, route := range router.Routes() {
			scope := p.fetchScope(route)
			if scope == "" {
				denied = append(denied, route)
				continue
			}
			rules = append(rules, fetchRoute{route.Name, [4]string{scope, strings.Join(route.Methods, " "), route.URI, route.Domain}})
		}
		grants := rules
		for _, route := range denied {
			guarded := slices.Contains(route.Middleware, boundaryName) || slices.Contains(route.Middleware, panelMiddlewareName)
			if guarded && strings.HasSuffix(route.URI, "/{fallback...}") {
				// Web and API fallbacks are checked by fetchBoundary.
				// The panel's own fallback always rejects unmatched URLs.
				continue
			}
			// A conflicting grant or a grant owned by another panel is
			// explicitly denied even when no other pattern overlaps it.
			deniedGrant := slices.Contains(route.Middleware, deniedGrantName) ||
				slices.Contains(route.Middleware, hostGrantName) || slices.Contains(route.Middleware, siteGrantName)
			if deniedGrant || slices.ContainsFunc(grants, func(grant fetchRoute) bool {
				return pathsOverlap(grant.rule[2], route.URI)
			}) {
				rules = append(rules, fetchRoute{rule: [4]string{"", strings.Join(route.Methods, " "), route.URI, route.Domain}})
			}
		}
		return rules
	})
}

func (h *panelHandler) fetchManifest(r *web.Request, destinations map[string]panelweb.NavigationItem) string {
	rules := make([][4]string, 0, len(h.fetchRoutes()))
	for _, route := range h.fetchRoutes() {
		if route.rule[0] == panelFetchScope {
			registered := h.registry.RoutesByName[route.name]
			if panelweb.CheckRouteVisibility(r, registered.Route) != nil || !featuregate.Active(r.Context(), registered.Feature) {
				continue
			}
			if !h.visibleFetchPage(registered, destinations) {
				continue
			}
		}
		rules = append(rules, route.rule)
	}
	data, _ := json.Marshal(struct {
		Independent bool        `json:"independent"`
		Routes      [][4]string `json:"routes"`
	}{h.config.independentAuth, rules})
	return string(data)
}

// Use only an explicitly associated static destination. A shared URL prefix
// or a route name says nothing about whether an operation belongs to a page.
// Dynamic destinations can be evaluated only with their own record parameters.
func (h *panelHandler) visibleFetchPage(route registeredRoute, destinations map[string]panelweb.NavigationItem) bool {
	if route.Destination == "" || h.registry.NavByID[route.Destination].Path == "" {
		return true
	}
	_, visible := destinations[route.Destination]
	return visible
}

// Exclude only provably disjoint prefixes. This is not a router: any
// disagreement about the scope of a URL is a refusal.
func pathsOverlap(a, b string) bool {
	for a != "" && b != "" {
		var left, right string
		left, a, _ = strings.Cut(strings.TrimPrefix(a, "/"), "/")
		right, b, _ = strings.Cut(strings.TrimPrefix(b, "/"), "/")
		if strings.ContainsAny(left+right, "{%") {
			return true
		}
		if left != right {
			return false
		}
	}
	return a == b || strings.ContainsAny(a+b, "{%")
}
