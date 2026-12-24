package panel

import (
	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource/fields"
	"github.com/gratiflow/flint-go/testdata/resource-modules/models"
)

func warehouse(configure func(*flint.Resource[models.Stock])) flint.Module {
	items := StockResource(configure,
		fields.Text("caption", "Caption", fields.Editable(), fields.Required()),
		fields.Integer("warehouse", "Warehouse"),
	)
	return InventoryModule(items)
}
