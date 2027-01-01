package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestAttentionRows(t *testing.T) {
	t.Parallel()
	req := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/staff", nil))
	rows := []panelweb.WidgetItem{
		{Label: "Hidden", Destination: "private", Tone: "danger"},
		{Label: "Normal"},
	}
	tones := []string{"neutral", "info", "success", "warning", "danger"}
	for _, tone := range tones {
		rows = append(rows, panelweb.WidgetItem{Label: tone, Destination: "jobs", Tone: tone})
	}
	widget := panelweb.DashboardWidget{
		Kind: panelweb.ListWidget, Key: "attention", Title: "Needs attention",
		Load: func(*web.Request) (panelweb.WidgetData, error) {
			return panelweb.WidgetData{Items: rows}, nil
		},
	}
	links := map[string]string{"jobs": "/staff/jobs"}
	got, ok := loadWidget(req, widget, links, nil)
	if !ok || got.Failed || len(got.Items) != 1+len(tones) || got.Items[0].Label != "Normal" {
		t.Fatalf("unexpected rows: %+v", got)
	}
	for i, tone := range tones {
		row := got.Items[i+1]
		if row.Tone != tone || row.Label != tone || row.URL != links["jobs"] {
			t.Errorf("row %d: %+v", i, row)
		}
	}
	data, err := json.Marshal(got.Items)
	if err != nil || strings.Count(string(data), `"tone":`) != len(tones) || strings.Contains(string(data), "Hidden") {
		t.Fatalf("unexpected projection: %s (%v)", data, err)
	}
	rows = append(rows, panelweb.WidgetItem{Label: "Invalid", Tone: "urgent"})
	if failed, visible := loadWidget(req, widget, links, nil); !visible || !failed.Failed || len(failed.Items) > 0 {
		t.Fatalf("invalid tone produced a partial widget: %+v", failed)
	}
}
