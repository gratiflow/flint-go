package bootstrap

import (
	"context"

	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func demoStores(editable, customRoutes bool) flint.Registration {
	definition := flint.Resource[models.DemoStore]{
		Key: "demo-stores", Title: "Demo stores", Titles: map[string]string{"ru": demoStoresRU},
		Navigation:   resource.Navigation{Icon: demoStoreIcon},
		Presentation: resource.Presentation{TitleField: demoCatalogNameKey, Create: resource.Modal, Edit: resource.Drawer},
		Fields: []flint.Field{
			fields.Integer("id", "ID", fields.Sortable()),
			demoCatalogName("Store", "Магазин", editable),
		},
		Scope:     crud.ModelScope((models.DemoStore{}).Active),
		Authorize: demoCatalogRead[models.DemoStore],
		RelationManagers: []flint.RelationManager[models.DemoStore]{
			flint.Related[models.DemoStore, models.DemoProduct]("products", "demo-products").
				Title("Products").Titles(map[string]string{"ru": demoProductsRU}).Columns("name", "detail.sku"),
		},
	}
	if editable {
		definition.Concurrency.RevisionColumn = starterRevisionColumn
		definition.SoftDelete = true
		definition.Scope = demoCatalogScope[models.DemoStore]
		definition.Authorize = demoCatalogPermission[models.DemoStore]
		definition.AfterWrite = protectAssignedStore
		demoCatalogWriters(&definition, "store")
		if customRoutes {
			definition.Routes = flint.ResourceRoutes{
				Show: flint.Get("/my-tasks/{id}/show", func(r *web.Request) *web.Response {
					return flint.Info(r, "Store overview", "Custom store page")
				}).Renders(flint.InfoPage),
				CreateForm: flint.Route{Path: "/my-tasks/new"},
				Update:     flint.Route{Method: "POST", Path: "/my-tasks/{id}/save"},
			}
			definition.Presentation.Inline = []string{demoCatalogNameKey}
			definition.Presentation.RowClick = resource.RowClickDrawer
			definition.Presentation.TitleField = ""
			for i := range definition.Fields {
				definition.Fields[i].HideOnDetail = true
			}
		}
	}
	return flint.Model(definition)
}

// Check inside the trash transaction, while the store is locked. The host can
// have existing profile assignments even after the optional module is disabled.
func protectAssignedStore(ctx context.Context, operation resource.Operation, store models.DemoStore) error {
	if operation != resource.Delete {
		return nil
	}
	present, err := schema.HasTable(ctx, "admin_profiles")
	if err != nil || !present {
		return err
	}
	assigned, err := model.Query[models.AdminProfile]().WhereEq("store_id", store.ID).Exists(ctx)
	if err != nil || !assigned {
		return err
	}
	return &resource.ValidationError{Fields: map[string]string{
		"_form": "Reassign the administrator profiles before moving this store to trash.",
	}}
}
