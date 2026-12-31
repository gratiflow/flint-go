package e2etest_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/operations"
)

func queuedImportWidget(catalog *flint.Resource[historyProduct]) flint.Module {
	team := crud.Scope("team", "Team", func(q *model.Builder[historyProduct], v string) *model.Builder[historyProduct] {
		return q.WhereEq("team", v)
	})
	catalog.Filters = []crud.Option[historyProduct]{crud.WithFilters(team)}
	return flint.Page(flint.PageOptions{
		ID: "catalog.desk", Title: "Desk", Path: "/desk", Authorize: func(*web.Request) error { return nil },
		Widgets: []dashboard.Widget{
			dashboard.ResourceList("north", "North").RequiredFilters(crud.Key[string]("team").Set("north")).From(applyKey),
		},
	})
}

func TestQueuedImportWidgetMembership(t *testing.T) {
	for _, tc := range []struct {
		name string
		move bool
	}{{"commit", false}, {"left widget", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := queuedImportPanel(t, nil, true)
			const path = "/manage/desk/_widgets/north/import/preview/queue"
			file := webtest.File{Field: "file", Name: "products.csv", Content: []byte(applyFile)}
			response := f.client.WithHeader("Accept", "application/json").WithHeader("Idempotency-Key", "widget-preview").
				Upload(path, url.Values{"format": {"csv"}}, file).AssertStatus(http.StatusAccepted)
			var op operations.Operation
			if err := json.Unmarshal([]byte(response.Body), &op); err != nil || op.ID == "" || op.Status != operations.Queued {
				t.Fatalf("preview admission: %+v %v", op, err)
			}
			f.run(t, op.ID, operations.Ready)
			preview, err := f.panel.Operations().ReadImportPreview(f.actor(), op.ID)
			if err != nil || !preview.CanApply || preview.Total != 3 {
				t.Fatalf("preview: %+v %v", preview, err)
			}
			apply := f.submit(t, op.ID)
			if tc.move {
				// Change only membership, leaving the revision and all import columns untouched.
				if _, err = db.Exec(f.actor(), "UPDATE history_products SET team='south' WHERE id=1"); err != nil {
					t.Fatal(err)
				}
				if denied := f.run(t, apply, operations.Failed); denied.Code != "forbidden" {
					t.Fatalf("denied: %+v", denied)
				}
				checkImportRollback(t, f.historyFixture, 1)
				return
			}
			f.run(t, apply, operations.Ready)
			report, err := f.panel.Operations().ReadImportReport(f.actor(), apply)
			if err != nil || report.Updated != 1 || report.Created != 1 || report.Unchanged != 1 {
				t.Fatalf("report: %+v %v", report, err)
			}
			f.checkWrites(t)
		})
	}
}
