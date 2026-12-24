package bootstrap

import (
	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/examples/starter/policies"
	"github.com/gratiflow/flint-go/resource/fields"
)

func adminProfileResource() flint.Registration {
	return flint.Model(flint.Resource[models.AdminProfile]{
		Key: "admin-profiles", Title: "Admin profiles",
		Titles: map[string]string{"ru": "Профили администраторов"},
		Fields: []flint.Field{
			fields.Text("user.email", "Host account"),
			fields.Text("title", "Job title", fields.Editable(), fields.Required()),
		},
		Concurrency: flint.Concurrency{RevisionColumn: starterRevisionColumn},

		Authorize: policies.AdminProfile,
		Scope:     demoCatalogScope[models.AdminProfile],
		Relations: []flint.Relation[models.AdminProfile]{
			flint.BelongsTo[models.AdminProfile]("store", "Assigned store", "store", crud.ModelScope((models.DemoStore{}).Active),
				func(store models.DemoStore) string { return store.Name }, fields.Editable(), fields.Required()),
		},
	},
	)
}
