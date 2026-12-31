package flint

import (
	"errors"
	"maps"
	"net/http"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/listquery"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// RowActionRef includes a named action from the source resource.
func RowActionRef(key string) dashboard.RowAction {
	return panelweb.RowRef(key, nil)
}

// RowAction makes a typed action available in just one list. The model
// must match the source resource. Its ordinary row and field policies apply.
func RowAction[T any](action RecordAction[T]) dashboard.RowAction {
	return panelweb.RowRef("", action)
}

// BulkActionRef selects a command and optionally narrows its allowed modes.
func BulkActionRef(key string, modes ...SelectionMode) dashboard.BulkAction {
	return panelweb.BulkRef(key, modes)
}

// GridWidget embeds a standalone grid. The source receives the validated
// query and must return only the viewer's authorized rows and summaries.
// Define the title, columns and query controls on grid, not the result rows.
func GridWidget(key string, grid Grid, source datagrid.Source[GridRow]) dashboard.Widget {
	grid.Columns = slices.Clone(grid.Columns)
	grid.Links = slices.Clone(grid.Links)
	for i := range grid.Links {
		grid.Links[i].Body = maps.Clone(grid.Links[i].Body)
	}
	grid.Filters = slices.Clone(grid.Filters)
	for i := range grid.Filters {
		grid.Filters[i].Choices = slices.Clone(grid.Filters[i].Choices)
	}
	grid.PageSizes = slices.Clone(grid.PageSizes)
	grid.SummaryFields = slices.Clone(grid.SummaryFields)
	widget := dashboard.Widget{Key: key, Title: grid.Title, Tooltip: grid.Tooltip, Span: 12, Kind: panelweb.GridWidget}
	_, err := (datagrid.Pagination{Strategy: grid.Query.Strategy, Sizes: grid.PageSizes}).Normalize()
	block := panelweb.PageBlock{Invalid: source == nil || !grid.valid() || len(grid.Rows) != 0 || err != nil}
	block.Grid = func(r *web.Request, path string) *web.Response {
		current := grid
		if err := current.ReadQuery(r, path); err != nil {
			return web.Abort(http.StatusBadRequest)
		}
		page, err := source(r.Context(), current.Query)
		switch {
		case accesscheck.IsPolicyDenial(err):
			return web.Abort(http.StatusForbidden)
		case errors.Is(err, resource.ErrNotFound):
			return web.Abort(http.StatusNotFound)
		case errors.Is(err, listquery.ErrInvalid), errors.Is(err, resource.ErrInvalidQuery):
			return web.Abort(http.StatusBadRequest)
		case err != nil:
			return web.Fail(err)
		}
		current.Rows, current.Summaries, current.Navigation = page.Rows, page.Summaries, page.Navigation
		current.Previous, current.Next = "", ""
		return renderGrid(r, current, true)
	}
	return panelweb.WithPageBlock(widget, block)
}
