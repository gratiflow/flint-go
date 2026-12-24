package panel

import (
	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource/fields"
	"github.com/gratiflow/flint-go/testdata/resource-modules/models"
)

func shop(configure func(*flint.Resource[models.Product])) flint.Module {
	items := ProductResource(configure,
		fields.Text("title", "Title", fields.Editable(), fields.Required()),
	)
	return InventoryModule(items)
}
