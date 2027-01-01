package flint

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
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
	hostFetchScope  = "host"
	siteFetchScope  = "site"
)

type fetchGrant struct {
	panel *Panel
	site  bool
}

// Laravel applies Without before ForRoute. Resolve the effective grant from
// the actual stack, including the panel that installed the boundary.
func (g fetchGrant) ForRoute(stack web.Stack) web.Middleware {
	// Bare routes have no Web or API boundary to identify a foreign
	// grant. An unmounted panel cannot grant access on any stack.
	if g.panel == nil || g.panel.operations.Load() == nil {
		return web.MiddlewareFunc(denyFetch)
	}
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
	return g.check(r, next, hostFetchScope)
}

func (g fetchGrant) withSite(r *web.Request, next web.Next) *web.Response {
	return g.check(r, next, siteFetchScope)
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
			grant = hostFetchScope
		case siteGrantName:
			grant = siteFetchScope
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
	name, scope, path, domain string
	methods                   []string
	hidden                    bool
}

func fetchGET(methods []string) bool {
	return slices.Equal(methods, []string{http.MethodGet, http.MethodHead}) ||
		slices.Equal(methods, []string{http.MethodGet})
}

func (route fetchRoute) targetMethod() string {
	if route.scope != hostFetchScope && route.scope != siteFetchScope {
		return ""
	}
	if fetchGET(route.methods) {
		return http.MethodGet
	}
	if len(route.methods) == 1 && writeMethod(route.methods[0]) {
		return route.methods[0]
	}
	return ""
}

// Match the same parameter shapes as the document policy. Never use Where
// or route precedence to discard a competing binding.
func (route fetchRoute) matches(method, host, path string) bool {
	if len(route.methods) != 0 && !slices.Contains(route.methods, method) {
		return false
	}
	if route.domain != "" && !fetchDomainMatches(route.domain, host) {
		return false
	}
	path = strings.TrimPrefix(path, "/")
	for segment := range strings.SplitSeq(strings.TrimPrefix(route.path, "/"), "/") {
		var value string
		value, path, _ = strings.Cut(path, "/")
		if strings.HasPrefix(segment, "{") {
			if strings.HasSuffix(segment, "...}") {
				return value != "" || segment == "{fallback...}"
			}
			if value == "" && !strings.HasSuffix(segment, "?}") {
				return false
			}
			continue
		}
		if literal, err := url.PathUnescape(segment); err != nil || literal != value {
			return false
		}
	}
	return path == ""
}

func fetchDomainMatches(domain, host string) bool {
	pattern, labels := strings.Split(domain, "."), strings.Split(host, ".")
	if len(pattern) != len(labels) {
		return false
	}
	for i, part := range pattern {
		if labels[i] == "" || !strings.HasPrefix(part, "{") && !strings.EqualFold(part, labels[i]) {
			return false
		}
	}
	return true
}

// Laravel lists fallbacks last and excludes them from named URL lookup.
// A wildcard called "fallback" on an ordinary route still competes for
// the request, including an unnamed one followed by other ordinary routes.
func fetchFallbackStart(router *routing.Router, routes []web.Route) int {
	n := len(routes)
	for n > 0 {
		route := routes[n-1]
		if !strings.HasSuffix(route.URI, "/{fallback...}") || !fetchGET(route.Methods) {
			break
		}
		if _, named := router.Lookup(route.Name); named {
			break
		}
		n--
	}
	return n
}

// Registration may continue after the panel is mounted. Snapshot the native
// table once, on first use, without caching an operator's grants.
func (p *Panel) projectFetchRoutes(router *routing.Router) func() []fetchRoute {
	return sync.OnceValue(func() []fetchRoute {
		var rules []fetchRoute
		var denied []web.Route
		routes := router.Routes()
		fallbacks := fetchFallbackStart(router, routes)
		for i, route := range routes {
			if i >= fallbacks && (slices.Contains(route.Middleware, boundaryName) ||
				slices.Contains(route.Middleware, panelMiddlewareName)) {
				// Web and API fallbacks are checked by fetchBoundary.
				// The panel's own fallback always rejects unmatched URLs.
				continue
			}
			scope := p.fetchScope(route)
			if scope == "" {
				denied = append(denied, route)
				continue
			}
			rules = append(rules, fetchRoute{
				name: route.Name, scope: scope, methods: route.Methods, path: route.URI, domain: route.Domain,
			})
		}
		grants := rules
		for _, route := range denied {
			// A conflicting grant or a grant owned by another panel is
			// explicitly denied even when no other pattern overlaps it.
			deniedGrant := slices.Contains(route.Middleware, deniedGrantName) ||
				slices.Contains(route.Middleware, hostGrantName) || slices.Contains(route.Middleware, siteGrantName)
			// Keep every competing route for FetchTo. Only the client
			// manifest omits unrelated application paths.
			hidden := !deniedGrant && !slices.ContainsFunc(grants, func(grant fetchRoute) bool {
				return pathsOverlap(grant.path, route.URI)
			})
			rules = append(rules, fetchRoute{methods: route.Methods, path: route.URI, domain: route.Domain, hidden: hidden})
		}
		return rules
	})
}

func (h *panelHandler) fetchManifest(r *web.Request, destinations map[string]panelweb.NavigationItem) string {
	rules := make([][4]string, 0, len(h.fetchRoutes()))
	for _, route := range h.fetchRoutes() {
		if route.hidden {
			continue
		}
		if route.scope == panelFetchScope {
			registered := h.registry.RoutesByName[route.name]
			if panelweb.CheckRouteVisibility(r, registered.Route) != nil || !featuregate.Active(r.Context(), registered.Feature) {
				continue
			}
			if !h.visibleFetchPage(registered, destinations) {
				continue
			}
		}
		rules = append(rules, [4]string{route.scope, strings.Join(route.methods, " "), route.path, route.domain})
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
