package panel

import (
	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource/fields"
	"github.com/gratiflow/flint-go/testdata/resource-modules/models"
)

func shop(configure func(*flint.Resource[models.Product])) flint.Module {
	fieldsList := []flint.Field{fields.Text("title", "Title", fields.Editable(), fields.Required())}
	conc := flint.Concurrency{RevisionColumn: "revision"}
	items := ProductResource(
		fieldsList,
		conc,
		configure,
	)
	return flint.Module{
		ID:        "app.inventory",
		Resources: []flint.Registration{items},
	}
}
