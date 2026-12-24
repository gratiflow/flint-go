package panel

import (
	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource/fields"
	"github.com/gratiflow/flint-go/testdata/resource-modules/models"
)

func warehouse(configure func(*flint.Resource[models.Stock])) flint.Module {
	fieldsList := []flint.Field{
		fields.Text("caption", "Caption", fields.Editable(), fields.Required()),
		fields.Integer("warehouse", "Warehouse"),
	}
	conc := flint.Concurrency{RevisionColumn: "version"}
	items := StockResource(
		fieldsList,
		conc,
		configure,
	)
	return flint.Module{
		ID:        "app.inventory",
		Resources: []flint.Registration{items},
	}
}
