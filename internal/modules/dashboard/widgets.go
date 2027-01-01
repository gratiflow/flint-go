package dashboard

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/workspace"
	"github.com/gratiflow/flint-go/resource"
)

type loadedWidget struct {
	panelweb.DashboardWidget
	Value      string                     `json:"value,omitempty"`
	Delta      *panelweb.WidgetDelta      `json:"delta,omitempty"`
	Chart      *panelweb.WidgetChart      `json:"chart,omitempty"`
	Table      *panelweb.WidgetTable      `json:"table,omitempty"`
	MetricURL  string                     `json:"metricUrl,omitempty"`
	Items      []widgetLink               `json:"items,omitempty"`
	Data       any                        `json:"data,omitempty"`
	Failed     bool                       `json:"failed,omitempty"`
	EmptyState *panelweb.WidgetEmptyState `json:"emptyState,omitempty"`
}

type widgetLink struct {
	panelweb.WidgetItem
	URL string `json:"url,omitempty"`
}

// Widgets extends Dashboard without replacing the default resource list.
// Any module can also contribute widgets via [panelweb.Module].Widgets; all widgets are
// aggregated in module order. Role previews do not call host-supplied providers.
func Widgets(widgets ...panelweb.DashboardWidget) panelweb.Module {
	items := slices.Clone(widgets)
	for i := range items {
		items[i].Titles = maps.Clone(items[i].Titles)
		if empty := items[i].EmptyState; empty != nil {
			items[i].EmptyState = &panelweb.WidgetEmptyState{Text: empty.Text, Translations: maps.Clone(empty.Translations)}
		}
	}
	return panelweb.Module{
		ID:       "flint.dashboard-widgets",
		Requires: []string{"flint.dashboard"},
		Widgets:  items,
		Validate: func() error { return ValidateWidgets(items) },
	}
}

func ShareWidgets(r *web.Request, state *panelweb.PanelState, items []panelweb.DashboardWidget,
	resources map[string]laravelmodel.Compiled,
) {
	if len(items) == 0 || state.Destination != panelweb.HomeDestination {
		return
	}
	if _, err := panelweb.VerifiedPrincipal(r.Context()); err != nil {
		return
	}
	links := make(map[string]string, len(state.Navigation))
	for _, link := range state.Navigation {
		if link.URL != "" {
			links[link.ID] = link.URL
		}
	}
	data := make([]loadedWidget, 0, len(items))
	for _, item := range items {
		if !featuregate.Active(r.Context(), item.Feature) {
			continue
		}
		if item.Destination != "" && links[item.Destination] == "" {
			continue
		}
		if panelweb.CheckAccess(r, item.Permission, item.Authorize) != nil {
			continue
		}
		if widget, ok := loadWidget(r, item, links, resources); ok {
			data = append(data, widget)
		}
	}
	state.Props["dashboardWidgets"] = data
}

func loadWidget(r *web.Request, item panelweb.DashboardWidget, links map[string]string,
	resources map[string]laravelmodel.Compiled,
) (loadedWidget, bool) {
	values, err := item.Load(r)
	if errors.Is(err, resource.ErrForbidden) {
		return loadedWidget{}, false
	}
	widget := loadedWidget{DashboardWidget: item, Failed: err != nil}
	widget.Titles = panelweb.ResolveLabels(r.Context(), widget.Title, widget.Titles, "flint.widgets."+widget.Key+".title")
	if err != nil {
		return widget, true
	}
	widget.Value = values.Value
	widget.Delta = values.Delta
	widget.Chart = values.Chart
	if values.Table != nil {
		widget.Table = projectWidgetTable(values.Table, links)
	}
	// Offer a drill-down only through the request's authorized navigation.
	if item.Kind == panelweb.MetricWidget && item.Destination != "" {
		widget.MetricURL = values.MetricURL()
		if widget.MetricURL == "" {
			widget.MetricURL = links[item.Destination]
		}
	}
	widget.Data = values.Data
	for _, entry := range values.Items {
		link, allow, err := widgetDestination(r, entry, links, resources)
		if err != nil {
			return loadedWidget{DashboardWidget: item, Failed: true}, true
		}
		if allow {
			switch entry.Tone {
			case "", "neutral", "info", "success", "warning", "danger":
			default:
				return loadedWidget{DashboardWidget: item, Failed: true}, true
			}
			widget.Items = append(widget.Items, widgetLink{WidgetItem: entry, URL: link})
		}
	}
	hasTable := widget.Table != nil && len(widget.Table.Rows) > 0
	if widget.Value == "" && len(widget.Items) == 0 && widget.Data == nil && !hasTable &&
		(widget.Chart == nil || len(widget.Chart.Series) == 0) {
		widget.EmptyState = item.EmptyState
	}
	return widget, item.Kind != panelweb.ActionsWidget || len(widget.Items) > 0
}

// ReadWidget projects one widget using the same link policies, localization
// and empty states as the home page.
func ReadWidget(r *web.Request, item panelweb.DashboardWidget, links map[string]string,
	resources map[string]laravelmodel.Compiled,
) *web.Response {
	widget, ok := loadWidget(r, item, links, resources)
	if !ok {
		return web.Abort(http.StatusNotFound)
	}
	if widget.Failed {
		return web.Abort(http.StatusInternalServerError)
	}
	return web.JSON(widget).WithHeader("Cache-Control", "private, no-store")
}

func projectWidgetTable(src *panelweb.WidgetTable, links map[string]string) *panelweb.WidgetTable {
	cols := make([]panelweb.WidgetTableColumn, len(src.Columns))
	for i, c := range src.Columns {
		c.Labels = maps.Clone(c.Labels)
		cols[i] = c
	}
	rows := make([]map[string]panelweb.WidgetTableCell, len(src.Rows))
	for i, row := range src.Rows {
		projected := make(map[string]panelweb.WidgetTableCell, len(row))
		for k, cell := range row {
			if cell.Destination != "" {
				cell.URL = links[cell.Destination]
			} else if cell.URL != "" && !panelweb.LocalURL(cell.URL) {
				cell.URL = ""
			}
			cell.Destination = ""
			projected[k] = cell
		}
		rows[i] = projected
	}
	return &panelweb.WidgetTable{Columns: cols, Rows: rows}
}

func validateWidgetKind(w panelweb.DashboardWidget) error {
	switch w.Kind {
	case panelweb.MetricWidget, panelweb.ActionsWidget:
		if w.EmptyState != nil {
			return fmt.Errorf("flint: dashboard widget %q needs a row widget kind for an empty state", w.Key)
		}
	case panelweb.ChartWidget, panelweb.DistributionWidget, panelweb.ListWidget,
		panelweb.ActivityWidget, panelweb.MonitorWidget, panelweb.TableWidget:
		if w.EmptyState != nil && strings.TrimSpace(w.EmptyState.Text) == "" {
			return fmt.Errorf("flint: dashboard widget %q needs nonblank empty state text", w.Key)
		}
	case panelweb.CustomWidget:
		if strings.TrimSpace(w.Component) == "" {
			return fmt.Errorf("flint: custom dashboard widget %q requires a component ID", w.Key)
		}
		if w.EmptyState != nil && strings.TrimSpace(w.EmptyState.Text) == "" {
			return fmt.Errorf("flint: dashboard widget %q needs nonblank empty state text", w.Key)
		}
	default:
		return errors.New("flint: unknown dashboard widget kind")
	}
	if w.Kind != panelweb.CustomWidget && strings.TrimSpace(w.Component) != "" {
		return fmt.Errorf("flint: dashboard widget %q sets a component ID on non-custom kind %q", w.Key, w.Kind)
	}
	return nil
}

func ValidateWidgets(items []panelweb.DashboardWidget) error {
	seen := map[string]bool{}
	if len(items) > 100 {
		return errors.New("flint: at most 100 dashboard widgets are supported")
	}
	for _, w := range items {
		if err := validateWidgetKind(w); err != nil {
			return err
		}
		if !workspace.ValidKey(w.Key) || seen[w.Key] {
			return fmt.Errorf("flint: invalid or duplicate dashboard widget key %q", w.Key)
		}
		if strings.TrimSpace(w.Title) == "" || w.Span < 1 || w.Span > 12 {
			return fmt.Errorf("flint: dashboard widget %q needs a title and span of 1 to 12", w.Key)
		}
		if w.Load == nil {
			return fmt.Errorf("flint: dashboard widget %q has an invalid declaration or missing data source", w.Key)
		}
		seen[w.Key] = true
	}
	return nil
}

func widgetDestination(r *web.Request, item panelweb.WidgetItem, links map[string]string,
	resources map[string]laravelmodel.Compiled,
) (string, bool, error) {
	if !item.Link.IsZero() {
		if item.Create || item.Destination != "" {
			return "", false, errors.New("resource list link cannot specify Create or Destination")
		}
		url, err := item.Link.URL(r)
		if accesscheck.IsPolicyDenial(err) || errors.Is(err, resource.ErrNotFound) {
			return "", false, nil
		}
		return url, url != "", err
	}
	target := links[item.Destination]
	if !item.Create {
		return target, item.Destination == "" || target != "", nil
	}
	key, ok := strings.CutPrefix(item.Destination, panelweb.ResourceIDPrefix)
	if !ok || target == "" {
		return "", false, nil
	}
	source := resources[key]
	if source == nil {
		return "", false, nil
	}
	err := source.Authorize(r, resource.Create)
	if accesscheck.IsPolicyDenial(err) || errors.Is(err, resource.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	action := panelweb.MutationURL(r, panelweb.ResourceURL(r, panelweb.ResourceTargets(source, key).CreateForm, ""))
	return action, action != "", nil
}
