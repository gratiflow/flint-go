package operations

import (
	"context"
	"net/http"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

type operationWidget struct {
	model     laravelmodel.Compiled
	authorize func(context.Context) error
}

// WidgetRoutes binds queue endpoints to the same compiled projection as the
// synchronous tools. Only the identity is stored in the encrypted command.
func (p *Service) WidgetRoutes(
	model laravelmodel.Compiled, path string, authorize func(context.Context) error, list panelweb.Route,
) []panelweb.Route {
	scope := laravelmodel.ResourceWidget(model)
	if scope == nil || authorize == nil {
		return nil
	}
	if p.widgets == nil {
		p.widgets = make(map[string]operationWidget)
	}
	p.widgets[scope.Identity()] = operationWidget{model, authorize}
	key := model.Definition().Key
	var routes []panelweb.Route
	if exp, ok := model.(laravelmodel.Exportable); ok && exp.CanQueueExport() {
		routes = append(routes, panelweb.Route{Method: http.MethodPost, Path: path + "/export/queue", Handler: p.exportCommand(key)})
	}
	if imp, ok := model.(laravelmodel.Importable); ok && imp.CanQueueImport() {
		limit := imp.ImportMaxBytes()
		routes = append(routes, panelweb.UploadRoute(path+"/import/preview/queue", p.previewCommand(key, limit), limit))
	}
	for i, route := range routes {
		next := route.Handler
		route.Handler = func(r *web.Request) *web.Response {
			ctx := scope.Context(r.Context())
			if err := model.Authorize(ctx, resource.List); err != nil {
				return operationError(err)
			}
			return next(r.WithContext(ctx))
		}
		routes[i] = panelweb.WithResourceListAccess(route, list)
	}
	return routes
}

// An unknown or changed declaration cannot fall back to the full resource.
func (p *Service) restoreWidget(ctx context.Context, key, identity string) (context.Context, error) {
	if identity == "" {
		return ctx, nil
	}
	w, ok := p.widgets[identity]
	if !ok || w.model.Definition().Key != key {
		return nil, resource.ErrForbidden
	}
	if err := w.authorize(ctx); err != nil {
		return nil, err
	}
	if err := w.model.Authorize(ctx, resource.List); err != nil {
		return nil, err
	}
	return laravelmodel.ResourceWidget(w.model).Context(ctx), nil
}

func (p *Service) scopedResource(key, identity string) laravelmodel.Compiled {
	if identity == "" {
		return p.resources[key]
	}
	w, ok := p.widgets[identity]
	if !ok || w.model.Definition().Key != key {
		return nil
	}
	return w.model
}

// WidgetAvailable checks the same operation owner as the panel document.
func (p *Service) WidgetAvailable(ctx context.Context) bool {
	_, err := p.operationOwner(ctx)
	return err == nil
}
