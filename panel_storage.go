package flint

import (
	"context"
	"net/http"

	"go.laravel.com/db"
	"go.laravel.com/view"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/inbox"
	"github.com/gratiflow/flint-go/internal/modules/operations"
	"github.com/gratiflow/flint-go/internal/panelregistry"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/workspace"
)

func (h *panelHandler) withTablePrefix(r *web.Request, next web.Next) *web.Response {
	// Independent panels mount on Laravel's bare router, outside Web and API.
	if scope := r.Header.Get(fetchHeader); scope != "" && scope != panelFetchScope {
		return web.Abort(http.StatusForbidden)
	}
	registered := h.registry.RoutesByName[r.Route().Name]
	route := registered.Route
	ctx := panelstore.WithPrefix(r.Context(), h.config.TablePrefix)
	ctx = panelweb.WithLocaleOptions(ctx, h.config.locales)
	widgetWrite := h.operations.widgetPages[registered.Module] != nil && route.Method != http.MethodGet
	if widgetWrite || registered.Module == operations.ModuleID || registered.Module == inbox.ModuleID ||
		panelweb.IsUploadRoute(route) ||
		panelweb.IsCollectionCommand(route) || (panelweb.IsFileRoute(route) && route.Method == http.MethodPost) {
		// Never authorize these commands against a stale session or staff grant.
		// This must precede both principal resolution and panel admission.
		ctx = db.ReadFromWriter(ctx)
	}
	panelweb.LimitUpload(r, route)
	ctx = panelweb.WithBasePath(ctx, h.config.BasePath)
	ctx = context.WithValue(ctx, panelRoutesKey{}, h)
	if h.registry.Modules[workspace.ModuleID] {
		ctx = workspace.Enable(ctx, h.workspaceGridDestination, h.workspaceDestinationAllowed, h.workspaceFilters)
	}
	r = r.WithContext(adminauth.WithSessionCookie(ctx, h.operations.adminSessionCookie))
	return next(view.Share(r, "flintBasePath", h.config.BasePath))
}

func (h *panelHandler) workspaceFilters(key string) func(string) bool {
	if block := h.operations.widgetGrids[key]; block != nil {
		return laravelmodel.ResourceWidget(block.model).LockedFilter
	}
	return nil
}

func (h *panelHandler) workspaceGridDestination(key string) string {
	// A page widget owns its own permission check, including parent groups.
	// The colon-separated key cannot coincide with a navigation ID.
	if h.operations.widgetGrids[key] != nil {
		return key
	}
	if custom, ok := h.operations.workspaceGrids[key]; ok {
		return custom
	}
	if _, registered := h.operations.resources[key]; registered {
		return ResourceDestination(key)
	}
	if key == accessAdministratorsID && h.registry.NavRoutes[accessAdministratorsPath].Page == accessAdministratorGridPage {
		return accessAdministratorsID
	}
	return ""
}

func (h *panelHandler) workspaceDestinationAllowed(r *web.Request, id string) bool {
	if block := h.operations.widgetGrids[id]; block != nil {
		return block.authorize(r) == nil
	}
	destination, ok := h.registry.NavByID[id]
	return ok && panelregistry.DestinationAllowed(destination, r, h.registry.NavRoutes[destination.Path])
}
