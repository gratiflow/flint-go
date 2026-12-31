package crud

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// WidgetRoutes installs a projection of the final patched resource. Keep
// its real key for policies, field rules, history and the business writer.
func WidgetRoutes(resources map[string]laravelmodel.Compiled, registration panelweb.Registration,
	cfg laravelmodel.WidgetConfig, path string,
) ([]panelweb.Route, laravelmodel.Compiled, error) {
	source := resources[cfg.Resource]
	if source == nil || panelweb.RegistrationKey(registration) != cfg.Resource {
		return nil, nil, fmt.Errorf("unknown resource %q", cfg.Resource)
	}
	compiled, w, err := laravelmodel.BindWidget(source, cfg)
	if err != nil {
		return nil, nil, err
	}
	def := compiled.Definition()
	h := handlerFor(compiled, resources, def, path)
	h.widget = w
	h.noEdit = cfg.NoEdit
	routes := panelweb.RegistrationRoutes(registration)
	if cfg.Command == "" && routes.List.Handler != nil {
		return nil, nil, fmt.Errorf("resource %q: custom HTTP List cannot render a widget", def.Key)
	}
	h.targets = widgetTargets(routes, path)
	var m panelweb.Module
	if cfg.Command != "" {
		m.Routes = []panelweb.Route{{Method: http.MethodGet, Path: path, Handler: h.widgetCommand}}
		h.installCollectionRoutes(&m, panelweb.Route{}, def.HasCollectionPlans)
	} else {
		if len(cfg.Required) != 0 && (routes.Update.Handler != nil || routes.Delete.Handler != nil ||
			routes.EditForm.Handler != nil || routes.Show.Handler != nil) {
			return nil, nil, fmt.Errorf("resource %q: custom HTTP record handlers cannot enforce required filters", def.Key)
		}

		if err := h.installPanelRoutes(&m, routes, "", "", ""); err != nil {
			return nil, nil, err
		}
		h.installAuxiliaryRoutes(&m, def, routes)
		if aud, ok := h.auditable(); ok && (aud.HasExternalHistory() || cfg.History && aud.HasHistory()) {
			h.installHistoryRoutes(&m)
		}
	}
	return h.wrapWidgetRoutes(m.Routes, routes.List, cfg), compiled, nil
}

func (h resourceHandler) hideWidgetRoute(route panelweb.Route, cfg laravelmodel.WidgetConfig) bool {
	if cfg.NoCreate && (route.Path == h.targets.Create && route.Method == h.targets.CreateMethod ||
		route.Path == h.targets.CreateForm || strings.HasPrefix(route.Path, h.base+"/create/")) {
		return true
	}
	return cfg.NoEdit && (route.Path == h.targets.Update && route.Method == h.targets.UpdateMethod ||
		route.Path == h.targets.EditForm || strings.HasPrefix(route.Path, h.targets.EditForm+"/") ||
		strings.HasPrefix(route.Path, h.base+"/{id}/sections/"))
}

func (h resourceHandler) wrapWidgetRoutes(
	routes []panelweb.Route, list panelweb.Route, cfg laravelmodel.WidgetConfig,
) []panelweb.Route {
	out := make([]panelweb.Route, 0, len(routes))
	for _, route := range routes {
		if h.hideWidgetRoute(route, cfg) {
			continue
		}
		route = panelweb.WidgetResourceRoute(route)
		hasAccess := route.Path == h.base && route.Method == http.MethodGet || panelweb.IsCollectionCommand(route)
		if cfg.Command != "" || !hasAccess {
			route = panelweb.WithResourceListAccess(route, list)
		}
		route.Handler = h.withWidget(route.Handler)
		if route.Precognition != nil {
			route.Precognition = h.withWidget(route.Precognition)
		}
		out = append(out, route)
	}
	return out
}

func widgetTargets(routes panelweb.ResourceRoutes, path string) laravelmodel.PanelTargets {
	targets := panelweb.RouteTargets(routes, "")
	targets.List = path
	targets.CreateForm = path + "/create"
	targets.EditForm = path + "/{id}/edit"
	targets.Show = path + "/{id}/view"
	targets.Create = path
	targets.Update, targets.Delete = path+"/{id}", path+"/{id}"
	if targets.DeleteMethod == targets.UpdateMethod {
		targets.Delete += "/delete"
	}
	return targets
}

func (h resourceHandler) withWidget(next web.Handler) web.Handler {
	return func(r *web.Request) *web.Response {
		r = r.WithContext(h.widget.Context(r.Context()))
		if err := h.resource.Authorize(r, resource.List); err != nil {
			return h.resourceError(r, err)
		}
		if r.URL.RawQuery != "" && !h.validWidgetFilters(r.URL.RawQuery) {
			return h.invalidListQuery(r)
		}
		return next(r).WithHeader("Cache-Control", "private, no-store")
	}
}

func (h resourceHandler) validWidgetFilters(raw string) bool {
	params, err := url.ParseQuery(raw)
	if err != nil {
		return false
	}
	filters := make(map[string]string)
	for name, values := range params {
		if key, ok := strings.CutPrefix(name, "filter."); ok {
			if len(values) != 1 {
				return false
			}
			filters[key] = values[0]
		}
	}
	return h.widget.Check(filters) == nil
}

func (h resourceHandler) widgetCommand(r *web.Request) *web.Response {
	ca, ok := h.resource.(laravelmodel.CollectionActionExecutable)
	if !ok {
		return h.resourceError(r, resource.ErrNotFound)
	}
	items, err := ca.AuthorizedCollectionActions(r)
	if err != nil {
		return h.resourceError(r, err)
	}
	if len(items) != 1 {
		return h.resourceError(r, resource.ErrForbidden)
	}
	if err = h.bindCollectionAction(r, &items[0], resource.Query{}); err != nil {
		return h.resourceError(r, err)
	}
	return web.JSON(map[string]any{"action": items[0]})
}

type requiredChoiceLabel struct {
	Label       string            `json:"label"`
	Labels      map[string]string `json:"labels,omitempty"`
	SourceLabel string            `json:"sourceLabel,omitempty"`
}

type requiredFilterLabel struct {
	Label  string               `json:"label"`
	Labels map[string]string    `json:"labels,omitempty"`
	Choice *requiredChoiceLabel `json:"choice,omitempty"`
}

func requiredLabels(ctx context.Context, def resource.Descriptor, required map[string]string) map[string]requiredFilterLabel {
	// Use only the authorized filters, before removing them from the editable controls.
	labels := make(map[string]requiredFilterLabel, len(required))
	for _, f := range def.Filters {
		raw, ok := required[f.Key]
		if !ok {
			continue
		}
		label := requiredFilterLabel{Label: f.Label, Labels: f.Labels}
		for _, choice := range f.Choices {
			if choice.Value == raw {
				label.Choice = &requiredChoiceLabel{}
				label.Choice.Label, label.Choice.Labels, label.Choice.SourceLabel = panelweb.ChoiceLabels(ctx, def.Key, f.Key, choice)
				break
			}
		}
		labels[f.Key] = label
	}
	return labels
}

func (h resourceHandler) widgetDescriptor(
	ctx context.Context, def resource.Descriptor,
) (resource.Descriptor, map[string]requiredFilterLabel) {
	required := h.widget.Required()
	labels := requiredLabels(ctx, def, required)
	def.Filters = slices.DeleteFunc(def.Filters, func(f resource.Filter) bool {
		_, locked := required[f.Key]
		return locked || h.widget.DisabledFilter(f.Key)
	})
	for i := range def.Filters {
		def.Filters[i].DefaultChecked = false
	}
	for i := range def.Fields {
		f := &def.Fields[i]
		if _, ok := required[f.Key]; ok || h.widget.DisabledFilter(f.Key) {
			f.Filter = false
		}
		if _, ok := required[f.ToggleFilter.Key]; ok || h.widget.DisabledFilter(f.ToggleFilter.Key) {
			f.ToggleFilter = resource.Filter{}
		}
	}
	if def.Presentation != nil && def.Presentation.Grid != nil {
		grid := def.Presentation.Grid
		if grid.FilterLinks != nil && h.widget.LockedFilter(grid.FilterLinks.Key) {
			grid.FilterLinks = nil
		}
		grid.Views = slices.DeleteFunc(grid.Views, func(view resource.GridView) bool {
			if h.widget.Check(view.Filters) != nil {
				return true
			}
			for key := range required {
				delete(view.Filters, key)
			}
			return false
		})
	}
	return def, labels
}

func (h resourceHandler) widgetBack(r *web.Request) string {
	path := h.base
	if at := strings.LastIndex(path, "/_widgets/"); at >= 0 {
		path = path[:at]
	}
	return panelweb.URL(panelweb.BasePath(r.Context()), path)
}
