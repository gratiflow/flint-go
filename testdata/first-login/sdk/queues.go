package main

import (
	"context"

	"go.laravel.com/model"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type DeskTicket struct {
	ID int64
	Station string
	Name string
	Status string
	Revision int64
}

func (DeskTicket) TableName() string { return "desk_tickets" }

func tickets(station string) flint.Registration {
	return flint.Model(flint.Resource[DeskTicket]{
		Key: "tickets", Title: "Tickets",
		Concurrency: flint.Revision("revision"),
		Fields: []flint.Field{
			fields.Text("name", "Name", fields.Editable(), fields.Required(), fields.Searchable()),
			fields.Select("status", "Status", []resource.Choice{
				{Value: "confirmed", Label: "Confirmed"}, {Value: "processing", Label: "Processing"},
			}, fields.Filterable()),
		},
		Presentation: resource.Presentation{Inline: []string{"name"}},
		Scope: func(_ context.Context, query *model.Builder[DeskTicket]) *model.Builder[DeskTicket] {
			return query.WhereEq("station", station)
		},
		Authorize: func(ctx context.Context, op resource.Operation, _ *DeskTicket) error {
			if _, ok := flint.PrincipalFrom(ctx); ok && (op == resource.List || op == resource.Update) {
				return nil
			}
			return resource.ErrForbidden
		},
	})
}

func orderDesk() flint.Module {
	const status crud.Key[string] = "status"
	return flint.Page(flint.PageOptions{
		ID: "order-desk", Title: "Order desk", Path: "/order-desk", Component: "OrderDesk",
		Widgets: []dashboard.Widget{
			dashboard.ResourceList("confirmed", "Confirmed").RequiredFilters(status.Set("confirmed")).From("tickets"),
			dashboard.ResourceList("processing", "Processing").RequiredFilters(status.Set("processing")).From("tickets"),
		},
	})
}
