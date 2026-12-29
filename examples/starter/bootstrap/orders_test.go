package bootstrap //nolint:testpackage // Exercise the starter's private calculation callbacks without a database.

import (
	"testing"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/models"
)

func TestDemoOrderDraftTotals(t *testing.T) {
	mat := models.DemoOrderItem{Price: 150_000, Quantity: 2}
	clip := models.DemoOrderItem{Price: 20_000, Quantity: 4}
	edited := clip
	edited.Quantity = 5
	for _, tt := range []struct {
		name  string
		items []models.DemoOrderItem
		want  int64
	}{
		{"empty", nil, 0},
		{"first item", []models.DemoOrderItem{mat}, 300_000},
		{"add", []models.DemoOrderItem{mat, clip}, 380_000},
		{"move up", []models.DemoOrderItem{clip, mat}, 380_000},
		{"change quantity", []models.DemoOrderItem{edited, mat}, 400_000},
		{"remove mat", []models.DemoOrderItem{edited}, 100_000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			order := models.DemoOrder{Items: tt.items, Total: 360_000}
			for i, item := range order.Items {
				amount, err := demoItemAmount(t.Context(), flint.Draft[models.DemoOrderItem]{Current: item})
				if err != nil {
					t.Fatal(err)
				}
				order.Items[i].Amount = amount
			}
			total, err := demoOrderTotal(t.Context(), flint.Draft[models.DemoOrder]{Current: order})
			if err != nil || total != tt.want {
				t.Fatalf("total = %d, err = %v, want %d", total, err, tt.want)
			}
		})
	}
}
