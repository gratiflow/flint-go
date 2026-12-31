package flint

import (
	"context"
	"net/http"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/modules/dashboard"
	"github.com/gratiflow/flint-go/internal/panelregistry"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/workspace"
	"github.com/gratiflow/flint-go/resource"
)

type widgetScreen struct {
	id               string
	document         panelweb.Route
	widgets, headers []*pageWidget
}

type pageWidget struct {
	screen            *widgetScreen
	parent            *pageWidget
	declaration       panelweb.DashboardWidget
	path, gridKey     string
	model             laravelmodel.Compiled
	list              panelweb.Route
	children, headers []*pageWidget
}

func (b *pageWidget) authorizePage(r *web.Request) error {
	if b.parent != nil {
		if err := b.parent.authorize(r); err != nil {
			return err
		}
	} else {
		if !featuregate.Active(r, b.screen.document.Feature) {
			return resource.ErrNotFound
		}
		if err := panelweb.CheckRouteAccess(r, b.screen.document); err != nil {
			return err
		}
	}
	w := b.declaration
	if !featuregate.Active(r, w.Feature) {
		return resource.ErrNotFound
	}
	if err := panelweb.CheckAccess(r, w.Permission, w.Authorize); err != nil {
		return err
	}
	if w.Destination != "" {
		h, _ := r.Context().Value(panelRoutesKey{}).(*panelHandler)
		if h == nil {
			return resource.ErrForbidden
		}
		dest, ok := h.registry.NavByID[w.Destination]
		if !ok || dest.Hidden || !panelregistry.DestinationAllowed(dest, r, h.registry.NavRoutes[dest.Path]) {
			return resource.ErrForbidden
		}
	}
	return nil
}

// Workspace and job requests do not pass through the projected CRUD routes.
func (b *pageWidget) authorize(r *web.Request) error {
	if err := b.authorizePage(r); err != nil {
		return err
	}
	if b.model == nil {
		return nil
	}
	if !featuregate.Active(r, b.list.Feature) {
		return resource.ErrNotFound
	}
	if err := panelweb.CheckRouteAccess(r, b.list); err != nil {
		return err
	}
	if err := b.model.Authorize(r.Context(), resource.List); err != nil {
		return err
	}
	if b.declaration.Kind == panelweb.CommandWidget {
		commands, ok := b.model.(laravelmodel.CollectionActionExecutable)
		if !ok {
			return resource.ErrForbidden
		}
		items, err := commands.AuthorizedCollectionActions(r.Context())
		if err != nil {
			return err
		}
		if len(items) != 1 {
			return resource.ErrForbidden
		}
	}
	return nil
}

// widgetJobPolicy adapts request-based policies to both downloads and jobs.
func widgetJobPolicy(path string, authorize func(*web.Request) error) func(context.Context) error {
	return func(ctx context.Context) error {
		r := panelweb.RequestFrom(ctx)
		if r == nil {
			raw, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			if err != nil {
				return err
			}
			r = web.NewRequest(raw)
		}
		// NewRequest installs a standalone kernel. Restore the worker's
		// application scope and current actor before evaluating any policy.
		return authorize(r.WithContext(ctx))
	}
}

func (b *pageWidget) read(r *web.Request) *web.Response {
	if grid := panelweb.Block(b.declaration).Grid; grid != nil {
		return grid(r, b.path)
	}
	h, ok := r.Context().Value(panelRoutesKey{}).(*panelHandler)
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	links := map[string]string{}
	for id, dest := range h.registry.AvailableDestinations(r) {
		if !h.registry.NavByID[id].Hidden && dest.URL != "" {
			links[id] = dest.URL
		}
	}
	return dashboard.ReadWidget(r, b.declaration, links, h.operations.resources)
}

type widgetNode struct {
	Titles        map[string]string   `json:"titles,omitempty"`
	SourceTitle   string              `json:"sourceTitle,omitempty"`
	Key           string              `json:"key"`
	Title         string              `json:"title"`
	Kind          panelweb.WidgetKind `json:"kind"`
	Span          int                 `json:"span"`
	Tooltip       string              `json:"tooltip,omitempty"`
	Component     string              `json:"component,omitempty"`
	URL           string              `json:"url,omitempty"`
	Columns       int                 `json:"columns,omitempty"`
	Items         []widgetNode        `json:"items,omitempty"`
	HeaderActions []widgetNode        `json:"headerActions,omitempty"`
	DisabledTools []string            `json:"disabledTools,omitempty"`
	WorkspaceKey  string              `json:"workspaceKey,omitempty"`
}

type widgetPageProps struct {
	ID            string       `json:"id"`
	Scope         string       `json:"scope"`
	Widgets       []widgetNode `json:"widgets"`
	HeaderActions []widgetNode `json:"headerActions,omitempty"`
}

func (s *widgetScreen) share(r *web.Request, state *PanelState) {
	scope := panelweb.WidgetVisitScope(r)
	if scope == "" {
		return
	}
	state.Props["widgetPage"] = widgetPageProps{
		ID: s.id, Scope: scope,
		Widgets: visibleWidgets(r, state, s.widgets), HeaderActions: visibleWidgets(r, state, s.headers),
	}
}

func localizeWidgets(ctx context.Context, nodes []widgetNode) {
	for i := range nodes {
		item := &nodes[i]
		key := "flint.widgets." + item.Key + ".title"
		item.Title, item.Titles, item.SourceTitle = panelweb.DisplayLabels(ctx, item.Title, item.Titles, key)
		localizeWidgets(ctx, item.Items)
		localizeWidgets(ctx, item.HeaderActions)
	}
}

func visibleWidgets(r *web.Request, state *PanelState, widgets []*pageWidget) []widgetNode {
	out := make([]widgetNode, 0, len(widgets))
	for _, b := range widgets {
		if b.authorize(r) != nil {
			continue
		}
		w := b.declaration
		spec := panelweb.Block(w)
		node := widgetNode{
			Key: w.Key, Kind: w.Kind, Span: w.Span, Component: w.Component, Tooltip: w.Tooltip, DisabledTools: spec.DisabledTools,
			Title: w.Title, Titles: w.Titles,
			Columns: spec.Columns, HeaderActions: visibleWidgets(r, state, b.headers),
		}
		if w.Kind == panelweb.GroupWidget {
			node.Items = visibleWidgets(r, state, b.children)
			if len(node.Items) == 0 {
				continue
			}
		} else {
			node.URL = panelweb.URL(panelweb.BasePath(r), b.path)
		}
		if b.gridKey != "" && workspace.Enabled(r) {
			node.WorkspaceKey = workspace.GridPrefix + b.gridKey
			data := panelweb.StateData(state)
			data.WidgetGridKeys = append(data.WidgetGridKeys, node.WorkspaceKey)
		}
		out = append(out, node)
	}
	return out
}
