package operations

import (
	"context"
	"errors"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type widgetOrder struct {
	ID   int64
	City string
}

func TestWidgetQueueBinding(t *testing.T) {
	t.Parallel()
	ctx := laraveltest.New(t, laravel.Options{}).Context()
	source, err := laravelmodel.Compile(resource.Definition[widgetOrder]{
		Key: "orders", Title: "Orders", Concurrency: resource.Concurrency{LastWriteWins: true},
		Fields: []resource.Field{fields.Text("city", "City", fields.Filterable())},
	}, laravelmodel.Options[widgetOrder]{
		Scope:     func(_ context.Context, q *model.Builder[widgetOrder]) *model.Builder[widgetOrder] { return q },
		Authorize: func(context.Context, resource.Operation, *widgetOrder) error { return nil },
		Export: laravelmodel.Export[widgetOrder]().Fields("city").Formats(excel.CSV).
			Authorize(func(context.Context) error { return nil }).AllowQueue(),
	})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{resources: map[string]laravelmodel.Compiled{"orders": source}}
	allowed := true
	register := func(city string) string {
		bound, w, err := laravelmodel.BindWidget(source, laravelmodel.WidgetConfig{
			PageID: "desk", WidgetKey: "one", Resource: "orders",
			Required: []crud.Argument{crud.Key[string]("city").Set(city)},
		})
		if err != nil {
			t.Fatal(err)
		}
		routes := service.WidgetRoutes(bound, "/desk/_widgets/one", func(context.Context) error {
			if !allowed {
				return resource.ErrForbidden
			}
			return nil
		}, panelweb.Route{})
		if len(routes) != 1 || routes[0].Path != "/desk/_widgets/one/export/queue" {
			t.Fatalf("routes: %+v", routes)
		}
		return w.Identity()
	}
	id := register("Perm")
	in := operationInput{ID: "op", Widget: id}
	payload, err := in.seal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	row := operationRow{Resource: "orders", Kind: exportKind, ID: "op", Payload: payload}
	saved, err := row.decode(ctx)
	if err != nil || saved.Widget != id {
		t.Fatalf("lost widget: %v %v", saved, err)
	}
	restored, err := service.restoreWidget(ctx, row.Resource, saved.Widget)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := service.operationModel(restored, row, &saved)
	if err != nil || bound == source || laravelmodel.ResourceWidget(bound).Identity() != id {
		t.Fatalf("wrong worker resource: %v", err)
	}
	if _, err := service.operationModel(ctx, row, &saved); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("missing context: %v", err)
	}
	allowed = false
	if _, err := service.restoreWidget(ctx, row.Resource, id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("revoked: %v", err)
	}
	allowed = true
	service.widgets = nil
	if _, err := service.restoreWidget(ctx, row.Resource, id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("removed: %v", err)
	}
	next := register("Moscow")
	if _, err := service.restoreWidget(ctx, row.Resource, id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("changed: %v", err)
	}
	original := operationCommand{kind: exportKind, resource: "orders", in: in}
	first, err := original.digest()
	if err != nil {
		t.Fatal(err)
	}
	original.in.Widget = next
	other, err := original.digest()
	if err != nil || other == first {
		t.Fatalf("idempotency collision: %v", err)
	}
}
