package crud_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestTypedPanelDisplayUsesStoredPermissions(t *testing.T) {
	t.Parallel()
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Fields[0] = fields.Text("title", "Title", fields.Column("name"), fields.Editable(),
		fields.DisplayUsing(func(row article) string { return "Title: " + row.Name }),
		fields.TooltipUsing(func(row article) string { return row.Name }),
		fields.LinkUsing(func(context.Context, article) string { return "/article" }))
	display := article{ID: 1, Name: "Service", Active: true}
	res.Handlers.List = func(context.Context, resource.Query) (datagrid.Page[article], error) {
		return datagrid.Page[article]{Rows: []article{display}, Total: 1, Page: 1, PageSize: 10}, nil
	}
	res.Handlers.Show = func(context.Context, article) (article, error) { return display, nil }
	var denyList bool
	res.Authorize = func(_ context.Context, op resource.Operation, row *article) error {
		if row == nil {
			return nil
		}
		if op == resource.List && denyList && row.TeamID == 1 {
			return resource.ErrForbidden
		}
		if (op == resource.Update || op == resource.Delete) && row.TeamID == 0 {
			return errors.New("mutation policy requires the stored team")
		}
		return nil
	}
	var hidden string
	res.AuthorizeRecordFields = func(_ context.Context, row article) (resource.FieldPolicy, error) {
		if row.Name == hidden {
			return resource.AllFields().Hide("title"), nil
		}
		return resource.AllFields(), nil
	}
	metric := dashboard.Metric("matching", "Matching").CountFrom(flint.ResourceLink("articles"))
	c := articlePanelClient(t, nil, flint.Dashboard(), flint.CRUD(flint.Model(res)), flint.DashboardWidgets(metric))
	seedActionArticles(t, c)
	c.Get("/office").AssertOK().AssertProp("dashboardWidgets.0.value", "1")
	for _, tc := range []struct{ path, prop string }{
		{articlesPath, "rows.0."}, {articlesPath + "/1/view", "record."},
	} {
		hidden, denyList = "", false
		c.Get(tc.path).AssertOK().AssertProp(tc.prop+"values.title", "Title: Service").
			AssertProp(tc.prop+"fieldTooltips.title", "Draft").AssertProp(tc.prop+"fieldLinks.title", "/article").
			AssertProp(tc.prop+"editUrl", articlesPath+"/1/edit").AssertProp(tc.prop+"deleteUrl", articlesPath+"/1").
			AssertProp(tc.prop+"revision", "1").AssertProp(tc.prop+"recordActions.0.url", activatePath).
			AssertPropMissing(tc.prop + "recordActions.0.disabled")
		for _, hidden = range []string{"Draft", "Service"} {
			c.Get(tc.path).AssertOK().AssertPropMissing(tc.prop + "values.title").
				AssertPropMissing(tc.prop + "fieldTooltips.title").AssertPropMissing(tc.prop + "fieldLinks.title")
		}
		denyList = true
		c.Get(tc.path).AssertStatus(http.StatusForbidden)
	}
}
