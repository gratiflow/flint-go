package panelweb

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
)

const (
	WidgetPageComponent            = "Flint/Widgets"
	ResourceListWidget  WidgetKind = "resource-list"
	GridWidget          WidgetKind = "grid"
	GroupWidget         WidgetKind = "group"
	CommandWidget       WidgetKind = "command"
)

// WidgetPage stays attached to its owning module. Module.Widgets belongs
// exclusively to the home page.
type WidgetPage struct {
	Widgets, HeaderActions []DashboardWidget
}

// WidgetVisitScope prevents reuse of a visit or a chunk across access changes.
// The digest is only a comparison key. Each request still checks its own grants.
func WidgetVisitScope(ctx context.Context) string {
	principal, err := VerifiedPrincipal(ctx)
	if err != nil {
		return ""
	}
	partition, _ := panelstore.Partition(ctx)
	var generation uint64
	if access, ok := accesscheck.From(ctx).(interface{ Generation() uint64 }); ok {
		generation = access.Generation()
	}
	scope := fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%d",
		panel.PreferenceKey(principal), BasePath(ctx), partition, accesscheck.AllowsMutation(ctx), generation)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))
}

// WidgetEndpoint narrows a projected route to the parent document's
// middleware and allowed presentations. Module middleware is applied by
// the registry to all the routes of this page.
func WidgetEndpoint(route, document Route, middleware []web.Middleware) Route {
	route.Middleware = slices.Concat(document.Middleware, middleware, route.Middleware)
	route.ReadOnlyView = route.ReadOnlyView && document.ReadOnlyView
	return route
}

// PageBlock carries server-only declarations. Trees are immutable after
// construction; no application callback or action configuration is a prop.
type PageBlock struct {
	Columns              int
	Items, HeaderActions []DashboardWidget
	List                 laravelmodel.WidgetConfig
	DisabledTools        []string
	Grid                 func(*web.Request, string) *web.Response
	Invalid              bool
}

func WithPageBlock(widget DashboardWidget, spec PageBlock) DashboardWidget {
	spec.Items = cloneDashboardWidgets(spec.Items)
	spec.HeaderActions = cloneDashboardWidgets(spec.HeaderActions)
	spec.DisabledTools = slices.Clone(spec.DisabledTools)
	widget.block = &spec
	return widget
}

func Block(widget DashboardWidget) PageBlock {
	if widget.block == nil {
		return PageBlock{}
	}
	return *widget.block
}

// WidgetRow and WidgetBulk keep the typed adapters in the public facade.
type (
	WidgetRow  struct{ value laravelmodel.WidgetRow }
	WidgetBulk struct{ value laravelmodel.WidgetBulk }
)

func RowRef(key string, local any) WidgetRow {
	return WidgetRow{value: laravelmodel.WidgetRow{Key: key, Local: local}}
}

func BulkRef(key string, modes []laravelmodel.SelectionMode) WidgetBulk {
	return WidgetBulk{value: laravelmodel.WidgetBulk{Key: key, Modes: slices.Clone(modes)}}
}

func Rows(values []WidgetRow) []laravelmodel.WidgetRow {
	rows := make([]laravelmodel.WidgetRow, len(values))
	for i, v := range values {
		rows[i] = v.value
	}
	return rows
}

func Bulk(values []WidgetBulk) []laravelmodel.WidgetBulk {
	actions := make([]laravelmodel.WidgetBulk, len(values))
	for i, v := range values {
		actions[i] = v.value
	}
	return actions
}
