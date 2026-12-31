package bootstrap

import (
	"context"
	"strings"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/resource"
)

func orderDesk() flint.Module {
	const (
		status crud.Key[string] = orderStatusKey
		method crud.Key[string] = fulfillmentKey
	)
	return flint.Page(flint.PageOptions{
		ID: "orders.desk", Path: "/order-desk", Title: "Order desk", Titles: orderRU("Обработка заказов"),
		Permission:    flint.ResourcePermission(demoOrdersKey, resource.List),
		HeaderActions: []dashboard.Widget{dashboard.ResourceCommand("print", demoOrdersKey, "labels")},
		Widgets: []dashboard.Widget{
			dashboard.ResourceList("confirmed", "Confirmed orders").Titles(orderRU("Подтверждённые заказы")).
				Span(6).RequiredFilters(status.Set(models.OrderConfirmed)).From(demoOrdersKey),
			dashboard.ResourceList("processing", "In progress").Titles(orderRU("В обработке")).
				Span(6).RequiredFilters(status.Set(models.OrderProcessing)).InitialFilters(method.Set("delivery")).From(demoOrdersKey),
			dashboard.Group("overview", "Overview").Titles(orderRU("Обзор")).Columns(2).Items(
				dashboard.Metric("total", "Total orders").Titles(orderRU("Всего заказов")).ForResource(demoOrdersKey).Count(),
				dashboard.Chart("breakdown", "Orders by status").Titles(orderRU("Заказы по статусам")).
					ForResource(demoOrdersKey).Series(orderChart),
			),
			flint.GridWidget("late", flint.Grid{
				Title: "Carrier delays", Description: "Sample delivery data from a separate source.", Searchable: true,
				Columns: []flint.GridColumn{{Key: "route", Label: "Route"}, {Key: "delay", Label: "Delay"}},
			}, loadDeliveries),
		},
	})
}

func orderChart(r *web.Request) (dashboard.WidgetChart, error) {
	items, err := orderDistribution(r)
	if err != nil {
		return dashboard.WidgetChart{}, err
	}
	series := dashboard.ChartSeries{Key: "orders", Label: "Orders", Labels: orderRU("Заказы")}
	for _, item := range items {
		series.Points = append(series.Points, dashboard.ChartPoint{Label: item.Label, Labels: item.Labels, Value: float64(item.Value)})
	}
	return dashboard.WidgetChart{Type: "bar", Series: []dashboard.ChartSeries{series}}, nil
}

// Local carrier fixture. A real integration would use the viewer in ctx to
// scope the carrier's request before applying the search and page parameters.
func loadDeliveries(ctx context.Context, q datagrid.Query) (datagrid.Page[flint.GridRow], error) {
	var rows []flint.GridRow
	for _, leg := range []struct{ id, route, delay string }{
		{"1", "Harbor to Central", "35 min"}, {"2", "East depot to Airport", "20 min"},
	} {
		if strings.Contains(strings.ToLower(leg.route), strings.ToLower(q.Search)) {
			rows = append(rows, flint.GridRow{ID: leg.id, Values: map[string]any{"route": leg.route, "delay": leg.delay}})
		}
	}
	page := datagrid.Page[flint.GridRow]{Page: q.Page, PageSize: q.PageSize, Total: len(rows)}
	if q.Page == 1 {
		page.Rows = rows
	}
	return page, ctx.Err()
}
