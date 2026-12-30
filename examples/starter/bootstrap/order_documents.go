package bootstrap

import (
	"context"
	"fmt"
	"strings"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func orderDocuments() []flint.CollectionAction {
	return []flint.CollectionAction{
		{
			Key: "manifest", Label: "Order manifest", Labels: map[string]string{"ru": "Реестр заказов"},
			Permission: "orders.manifest", Selection: []flint.SelectionMode{flint.SelectedRows},
			Apply: func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
				var document strings.Builder
				_, _ = document.WriteString("Order,Revision\n")
				err := in.Selection.ForEachBatch(ctx, 100, func(rows []resource.RevisionedID) error {
					for _, row := range rows {
						fmt.Fprintf(&document, "%s,%s\n", row.ID, row.Revision)
					}
					return nil
				})
				if err != nil {
					return flint.ActionEffect{}, err
				}
				return flint.ActionEffect{Download: &flint.ActionDownload{
					Filename: "orders.csv", ContentType: "text/csv", Data: []byte(document.String()),
				}}, nil
			},
		},
		{
			Key: "labels", Label: "Blank labels", Labels: map[string]string{"ru": "Пустые этикетки"},
			Permission: "orders.manifest",
			Fields: []flint.Field{
				fields.Text("heading", "Heading", fields.Required(), fields.Labels(map[string]string{"ru": "Заголовок"})),
			},
			Plan: planLabels, Apply: printLabels,
		},
	}
}

const labelVersion = "sheet-8-v1"

func planLabels(ctx context.Context, in flint.CollectionInput) (flint.ActionPlan, error) {
	heading, _ := in.Values["heading"].(string)
	canPrint := len([]rune(heading)) <= 32 && !strings.ContainsAny(heading, "\r\n")
	summary := "8 labels · " + heading
	if !canPrint {
		summary = "Use one line of up to 32 characters."
	}
	if flint.ActionLocale(ctx) == "ru" {
		summary = "8 этикеток · " + heading
		if !canPrint {
			summary = "Введите одну строку длиной до 32 символов."
		}
	}
	return flint.ActionPlan{CanApply: canPrint, Version: labelVersion, Summary: summary}, nil
}

func printLabels(_ context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
	if in.PlanVersion != labelVersion {
		return flint.ActionEffect{}, flint.ErrPlanChanged
	}
	heading, _ := in.Values["heading"].(string)
	return flint.ActionEffect{Download: &flint.ActionDownload{
		Filename: "labels.txt", ContentType: "text/plain", Data: []byte(strings.Repeat(heading+"\n________________\n\n", 8)),
	}}, nil
}
