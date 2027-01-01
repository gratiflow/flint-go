package main

import (
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
)

func TestConsumerAttentionThreshold(t *testing.T) {
	t.Parallel()
	q := attentionQueue{key: "deliveries", criticalAfter: 30}
	for age, want := range map[int64]string{0: "warning", 29: "warning", 30: "danger", 31: "danger"} {
		if row := q.item(2, age); row.Tone != want || row.Value != 2 || row.Link.ResourceKey() != q.key {
			t.Errorf("age %d: %+v", age, row)
		}
	}
}

func TestConsumerAttentionDestinations(t *testing.T) {
	t.Parallel()
	panel := flint.New(flint.Config{
		ClientFS: consumerClientFS(flint.React), BasePath: "/office", Authorize: allowPanel,
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "consumer", Subject: "owner"}, true, nil
		},
	}, flint.Dashboard(), flint.CRUD(), needsAttention())
	client := openConsumer(t, panel, []db.Migration{{Name: "2026_12_19_200000_create_attention_cases", Run: createAttentionCases}})
	if err := seedAttentionCases(client.Context()); err != nil {
		t.Fatal(err)
	}
	const delivery = "/office/deliveries?filter.state=failed"
	const operation = "/office/reconciliation?filter.state=unconfirmed"
	client.Get("/office").AssertOK().
		AssertProp("dashboardWidgets.0.value", "2").AssertProp("dashboardWidgets.0.metricUrl", delivery).
		AssertProp("dashboardWidgets.1.value", "1").AssertProp("dashboardWidgets.1.metricUrl", operation).
		AssertProp("dashboardWidgets.2.items.0.url", delivery).AssertProp("dashboardWidgets.2.items.0.tone", "danger").
		AssertProp("dashboardWidgets.2.items.0.detail", "Critical · 2 · oldest 34 min").
		AssertProp("dashboardWidgets.2.items.1.url", operation).AssertProp("dashboardWidgets.2.items.1.tone", "warning").
		AssertProp("dashboardWidgets.2.items.1.detail", "Check · 1 · oldest 12 min")
	client.Get(delivery).AssertOK().AssertProp("total", 2)
	client.Get(operation).AssertOK().AssertProp("total", 1)
	client.Get("/office/reconciliation?filter.state=failed").AssertOK().AssertProp("total", 0)
	if _, err := db.Exec(client.Context(), "UPDATE attention_cases SET state = 'resolved'"); err != nil {
		t.Fatal(err)
	}
	client.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.value", "0").AssertProp("dashboardWidgets.1.value", "0").
		AssertPropMissing("dashboardWidgets.2.items").AssertProp("dashboardWidgets.2.emptyState.text", "Nothing needs attention.")
}
