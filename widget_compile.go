package flint

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	admincrud "github.com/gratiflow/flint-go/internal/modules/crud"
	"github.com/gratiflow/flint-go/internal/modules/dashboard"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

// Resolve resource-backed declarations after patches, routes and the optional
// background service have been installed.
type widgetCompiler struct {
	ctx           *compileContext
	module        *Module
	screen        *widgetScreen
	seen          map[string]bool
	registrations map[string]panelweb.Registration
	middleware    []web.Middleware
}

func compileWidgetPages(ctx *compileContext) error {
	ops := ctx.operations
	ops.widgetPages = make(map[string]*widgetScreen)
	ops.widgetGrids = make(map[string]*pageWidget)
	c := widgetCompiler{ctx: ctx, registrations: make(map[string]panelweb.Registration)}
	for _, m := range ctx.modules {
		if panelweb.ProvidesCRUD(m) {
			c.middleware = m.Middleware
		}
		for _, reg := range m.Resources {
			c.registrations[panelweb.RegistrationKey(reg)] = reg
		}
	}
	for i := range ctx.modules {
		m := &ctx.modules[i]
		layout, ok := panelweb.ModuleFeature(*m).(panelweb.WidgetPage)
		if !ok {
			continue
		}
		if len(m.Routes) == 0 || strings.ContainsAny(m.Routes[0].Path, "{}") {
			return fmt.Errorf("flint: widget page %q needs a static path", m.ID)
		}
		c.module = m
		c.seen = make(map[string]bool)
		c.screen = &widgetScreen{id: m.ID, document: m.Routes[0]}
		var err error
		c.screen.widgets, err = c.compile(layout.Widgets, nil, false)
		if err == nil {
			c.screen.headers, err = c.compile(layout.HeaderActions, nil, true)
		}
		if err != nil {
			return fmt.Errorf("flint: page %q: %w", m.ID, err)
		}
		ops.widgetPages[m.ID] = c.screen
	}
	return nil
}

func (c *widgetCompiler) compile(items []panelweb.DashboardWidget, parent *pageWidget, header bool) ([]*pageWidget, error) {
	out := make([]*pageWidget, 0, len(items))
	for _, w := range items {
		if !identifier.Module.MatchString(w.Key) || c.seen[w.Key] {
			return nil, fmt.Errorf("invalid or duplicate widget key %q", w.Key)
		}
		c.seen[w.Key] = true
		if header && w.Kind != panelweb.CommandWidget {
			return nil, fmt.Errorf("header widget %q must be a resource command", w.Key)
		}
		if w.Authorize == nil && w.Permission == "" && w.Destination == "" {
			w.Authorize = c.module.DefaultAuthorize
		}
		block := &pageWidget{declaration: w, screen: c.screen, parent: parent}
		if err := c.bind(block); err != nil {
			return nil, fmt.Errorf("widget %q: %w", w.Key, err)
		}
		out = append(out, block)
	}
	return out, nil
}

func (c *widgetCompiler) permissions(keys ...string) error {
	for _, key := range keys {
		if key == "" {
			continue
		}
		if c.ctx.panel.config.access == nil {
			return fmt.Errorf("permission %q requires Access", key)
		}
		if !slices.Contains(c.module.Permissions, key) {
			c.module.Permissions = append(c.module.Permissions, key)
		}
	}
	return nil
}

func (c *widgetCompiler) bind(b *pageWidget) error {
	w := b.declaration
	spec := panelweb.Block(w)
	if spec.Invalid || strings.TrimSpace(w.Title) == "" || w.Span < 1 || w.Span > 12 {
		return errors.New("invalid declaration, title or span")
	}
	if err := c.permissions(w.Permission); err != nil {
		return err
	}
	b.path = strings.TrimSuffix(c.screen.document.Path, "/") + "/_widgets/" + w.Key
	var err error
	switch w.Kind {
	case panelweb.GroupWidget:
		if len(spec.Items) == 0 || spec.Columns < 1 || spec.Columns > 12 {
			return errors.New("group requires children and 1 to 12 columns")
		}
		b.children, err = c.compile(spec.Items, b, false)
		return err
	case panelweb.ResourceListWidget, panelweb.CommandWidget:
		if (w.Kind == panelweb.CommandWidget) != (spec.List.Command != "") {
			return errors.New("inconsistent resource command")
		}
		if err = c.bindResource(b, spec.List); err != nil {
			return err
		}
		b.headers, err = c.compile(spec.HeaderActions, b, true)
		return err
	case panelweb.GridWidget:
		if spec.Grid == nil {
			return errors.New("missing grid source")
		}
	default:
		single := []panelweb.DashboardWidget{w}
		if err = dashboard.ValidateWidgets(single); err != nil {
			return err
		}
		if err = panelweb.ValidateWidgetLinks(single, c.ctx.operations.resources); err != nil {
			return err
		}
	}
	route := panelweb.Route{Method: http.MethodGet, Path: b.path, Handler: b.read}.API()
	c.mount(b, route, nil)
	return nil
}

func (c *widgetCompiler) bindResource(b *pageWidget, cfg laravelmodel.WidgetConfig) error {
	cfg.PageID, cfg.WidgetKey, cfg.History = c.screen.id, b.declaration.Key, c.ctx.panel.config.Journal != nil
	ops := c.ctx.operations
	reg := c.registrations[cfg.Resource]
	routes, model, err := admincrud.WidgetRoutes(ops.resources, reg, cfg, b.path)
	if err != nil {
		return err
	}
	b.model, b.list = model, panelweb.RegistrationRoutes(reg).List
	if err = c.ctx.bundle.CheckComponents(model.Definition()); err != nil {
		return err
	}
	if actions, ok := model.(laravelmodel.ActionExecutable); ok {
		if err = c.permissions(actions.ActionPermissions()...); err != nil {
			return err
		}
	}
	if cfg.Command == "" {
		b.gridKey = "widget:" + cfg.PageID + ":" + cfg.WidgetKey
		if len(b.gridKey) > 255 {
			return errors.New("workspace key exceeds 255 bytes")
		}
		ops.widgetGrids[b.gridKey] = b
		if ops.background != nil {
			policy := widgetJobPolicy(b.path, b.authorize)
			routes = append(routes, ops.background.WidgetRoutes(model, b.path, policy, b.list)...)
		}
	}
	for _, route := range routes {
		if route.Path == b.path && route.Method == http.MethodGet {
			route = route.API()
			if service := ops.background; service != nil && cfg.Command == "" {
				read := route.Handler
				route.Handler = func(r *web.Request) *web.Response {
					if service.WidgetAvailable(r.Context()) {
						r = panelweb.WithOperations(r)
					}
					return read(r)
				}
			}
		}
		c.mount(b, route, c.middleware)
	}
	return nil
}

func (c *widgetCompiler) mount(b *pageWidget, route panelweb.Route, middleware []web.Middleware) {
	route = panelweb.WidgetEndpoint(route, c.screen.document, middleware)
	// The projected CRUD handler already checks the source list policy.
	route = route.Policy(b.authorizePage)
	c.module.Routes = append(c.module.Routes, route)
}
