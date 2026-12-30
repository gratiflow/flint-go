package main

import (
	"context"

	"go.laravel.com/model"
	"go.laravel.com/validation"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type DeskOrder struct {
	ID int64
	Station string
	Name string
	Region string
	Amount int64
	Revision int64
}

func (DeskOrder) TableName() string { return "desk_orders" }

type DeskGrant struct {
	ID int64
	Station string
}

func (DeskGrant) TableName() string { return "desk_grants" }

func orders(key, station string, scroll bool) flint.Registration {
	style := datagrid.PreviousNext
	edit := resource.Drawer
	batch := []string{"name"}
	if scroll {
		style = datagrid.LoadMore
		edit = resource.Modal
		batch = nil
	}
	return flint.Model(flint.Resource[DeskOrder]{
		Key: key, Title: "Desk orders",
		Concurrency: flint.Revision("revision"),
		Pagination: datagrid.Pagination{Style: style, DefaultSize: 3},
		Routes: flint.ResourceRoutes{Update: flint.Route{Method: "POST", Path: "/desk-orders/{id}/save"}},
		Fields: []flint.Field{
			fields.Text("name", "Name", fields.Editable(), fields.Required(), fields.Searchable(), fields.Sortable()),
			fields.Select("region", "Region", []resource.Choice{
				{Value: "east", Label: "East"}, {Value: "west", Label: "West"},
			}, fields.Filterable()),
			fields.Integer("amount", "Amount", fields.Currency("USD")),
		},
		Presentation: resource.Presentation{
			Edit:   edit,
			Inline: []string{"name"},
			Grid: &resource.GridPresentation{Views: []resource.GridView{
				{ID: "compact", Name: "Compact", Layout: &resource.GridLayout{
					Columns: []resource.GridColumn{{Key: "amount", Hidden: true}},
				}},
				{ID: "full", Name: "Full"},
			}},
		},
		Scope: func(_ context.Context, query *model.Builder[DeskOrder]) *model.Builder[DeskOrder] {
			return query.WhereEq("station", station)
		},
		Authorize: func(ctx context.Context, op resource.Operation, row *DeskOrder) error {
			if _, ok := flint.PrincipalFrom(ctx); ok && (op == resource.List ||
				op == resource.Update && (row == nil || row.Region == "east")) {
				return nil
			}
			return resource.ErrForbidden
		},
		AuthorizeFields: func(ctx context.Context) (resource.FieldPolicy, error) {
			allowed, err := model.Query[DeskGrant]().WhereEq("station", station).Exists(ctx)
			if !allowed {
				return resource.AllFields().Hide("amount"), err
			}
			return resource.AllFields(), err
		},
		AuthorizeRecordFields: func(_ context.Context, row DeskOrder) (resource.FieldPolicy, error) {
			if row.Region == "west" {
				return resource.AllFields().ReadOnly("name").Hide("amount"), nil
			}
			return resource.AllFields(), nil
		},
		ValidateUpdate: func(_ context.Context, row DeskOrder) (validation.Errors, error) {
			var invalid validation.Errors
			if row.Name == "Reserved" {
				invalid.Add("name", "Choose another name.")
			}
			return invalid, nil
		},
		BulkUpdates: []flint.BulkUpdate{{Key: "mark", Label: "Mark orders", Values: map[string]any{"name": "Marked"}}},
		BatchEdit: batch,
	})
}
