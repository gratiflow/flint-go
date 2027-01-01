package main

import (
	"context"
	"errors"
	"fmt"

	"go.laravel.com/model"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

// The host supplies a snapshot from its delivery and reconciliation services.
// Minutes is the age at the time of the snapshot.
type AttentionCase struct {
	ID        int64
	Queue     string
	Reference string
	State     string
	Minutes   int64
}

func createAttentionCases(ctx context.Context) error {
	return schema.Create(ctx, "attention_cases", func(table *schema.Blueprint) {
		table.ID()
		table.String("queue")
		table.String("reference")
		table.String("state")
		table.BigInteger("minutes")
	})
}

func seedAttentionCases(ctx context.Context) error {
	for _, row := range []AttentionCase{
		{Queue: "deliveries", Reference: "Receipt 71", State: "failed", Minutes: 34},
		{Queue: "deliveries", Reference: "Receipt 72", State: "delivered", Minutes: 90},
		{Queue: "deliveries", Reference: "Receipt 73", State: "failed", Minutes: 8},
		{Queue: "reconciliation", Reference: "Transfer 24", State: "unconfirmed", Minutes: 12},
		{Queue: "reconciliation", Reference: "Transfer 25", State: "confirmed", Minutes: 80},
	} {
		if err := model.Create(ctx, &row); err != nil {
			return err
		}
	}
	return nil
}

type attentionQueue struct {
	key, title, russian, state string
	criticalAfter              int64
}

func (q attentionQueue) scoped(_ context.Context, rows *model.Builder[AttentionCase]) *model.Builder[AttentionCase] {
	return rows.WhereEq("queue", q.key)
}

func (q attentionQueue) link() flint.ResourceListLink {
	return flint.ResourceLink(q.key).Filters(crud.Key[string]("state").Set(q.state))
}

func (q attentionQueue) resource() flint.Registration {
	return flint.Model(flint.Resource[AttentionCase]{
		Key: q.key, Title: q.title, Titles: map[string]string{"ru": q.russian}, Scope: q.scoped,
		Authorize: func(ctx context.Context, op resource.Operation, _ *AttentionCase) error {
			if _, ok := flint.PrincipalFrom(ctx); ok && op == resource.List {
				return nil
			}
			return resource.ErrForbidden
		},
		Fields: []flint.Field{
			fields.Text("reference", "Reference", fields.Labels(map[string]string{"ru": "Номер"})),
			fields.Text("state", "State", fields.Filterable(), fields.Labels(map[string]string{"ru": "Состояние"})),
			fields.Integer("minutes", "Age (min)", fields.Labels(map[string]string{"ru": "Возраст (мин)"})),
		},
	})
}

func (q attentionQueue) item(total, oldest int64) dashboard.WidgetItem {
	tone, severity, russian := "warning", "Check", "Проверить"
	if oldest >= q.criticalAfter {
		tone, severity, russian = "danger", "Critical", "Критично"
	}
	return dashboard.WidgetItem{
		Label: q.title, Labels: map[string]string{"ru": q.russian}, Link: q.link(), Tone: tone, Value: total,
		Detail:  fmt.Sprintf("%s · %d · oldest %d min", severity, total, oldest),
		Details: map[string]string{"ru": fmt.Sprintf("%s · %d · до %d мин", russian, total, oldest)},
	}
}

// Each queue has its own resource.list grant. Check the destination before
// reading its aggregate and let Flint resolve the same link on projection.
func needsAttention() flint.Module {
	queues := []attentionQueue{
		{"deliveries", "Failed deliveries", "Ошибки доставки", "failed", 30},
		{"reconciliation", "Unconfirmed operations", "Операции без подтверждения", "unconfirmed", 15},
	}
	module := flint.Module{ID: "attention"}
	for _, q := range queues {
		module.Resources = append(module.Resources, q.resource())
		metric := dashboard.Metric(q.key+"-count", q.title).Titles(map[string]string{"ru": q.russian})
		module.Widgets = append(module.Widgets, metric.CountFrom(q.link()))
	}
	list := dashboard.List("attention", "Needs attention").Titles(map[string]string{"ru": "Требуют внимания"}).
		Span(6).EmptyState("Nothing needs attention.", map[string]string{"ru": "Нет задач для проверки."})
	module.Widgets = append(module.Widgets, list.Rows(func(r *web.Request) ([]dashboard.WidgetItem, error) {
		var items []dashboard.WidgetItem
		for _, q := range queues {
			if _, err := q.link().URL(r); errors.Is(err, resource.ErrForbidden) || errors.Is(err, resource.ErrNotFound) {
				continue
			} else if err != nil {
				return nil, err
			}
			var counts []struct {
				State         string
				Total, Oldest int64
			}
			err := q.scoped(r, model.Query[AttentionCase]()).WhereEq("state", q.state).
				GroupBy("state").Select("state").SelectRaw("COUNT(*) AS total, MAX(minutes) AS oldest").GetInto(r, &counts)
			if err != nil {
				return nil, err
			}
			if len(counts) != 0 && counts[0].Total > 0 {
				items = append(items, q.item(counts[0].Total, counts[0].Oldest))
			}
		}
		return items, nil
	}))
	return module
}
