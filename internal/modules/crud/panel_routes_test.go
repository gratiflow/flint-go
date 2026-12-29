package crud_test

import (
	"context"
	"net/http"
	"testing"

	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestPanelRouteOverrides(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Fields[0] = fields.Text("title", "Title", fields.Column("name"), fields.Editable(), fields.Precognition(rule.Max(16)))
	var calls, removed int
	res.Routes = flint.ResourceRoutes{
		List:       flint.Route{Path: "/work"},
		CreateForm: flint.Route{Path: "/work/new"},
		EditForm:   flint.Route{Path: "/work/{id}/change"},
		Show:       flint.Route{Path: "/work/{id}/show"},
		Update:     flint.Route{Method: "POST", Path: "/work/{id}/save"},
		Delete: flint.Post("/work/{id}/remove", func(r *web.Request) *web.Response {
			removed++
			return web.JSON(map[string]string{"removed": r.PathValue("id")})
		}),
	}
	res.Handlers.Update = func(_ context.Context, change flint.ResourceUpdate[article]) error {
		calls++
		if change.Original.Name != "Draft" || change.Original.ID != 1 || change.Revision != "1" ||
			change.Values["title"] != change.Candidate.Name || len(change.Values) != 1 {
			t.Fatalf("bad change: %+v", change)
		}
		if change.Candidate.Name == "Timeout" {
			return context.DeadlineExceeded
		}
		if change.Candidate.Name == "Invalid" {
			return &resource.ValidationError{Fields: map[string]string{"title": "Rejected"}}
		}
		return nil
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	c.Get("/office/work").AssertOK().AssertProp("resource.url", "/office/work").AssertProp("resource.collectionUrl", articlesPath).
		AssertProp("resource.createUrl", "/office/work/new").AssertProp("rows.0.editUrl", "/office/work/1/change").
		AssertProp("rows.0.viewUrl", "/office/work/1/show").AssertProp("rows.0.deleteUrl", "/office/work/1/remove").
		AssertProp("rows.0.deleteMethod", "POST").AssertProp("rows.0.recordActions.0.url", activatePath)
	c.Get("/office/work/new").AssertOK().AssertProp("submitUrl", articlesPath)
	c.Get("/office/work/1/show").AssertOK().AssertProp("record.values.title", "Draft")
	c.Get("/office/work/1/change").AssertOK().AssertProp("submitUrl", "/office/work/1/save").
		AssertProp("submitMethod", "POST").AssertProp("deleteMethod", "POST").AssertProp("deleteUrl", "/office/work/1/remove")
	input := func(name, rev string) map[string]any {
		return map[string]any{"revision": rev, "values": map[string]string{"title": name}}
	}
	const target = "/office/work/1/save"
	c.WithPrecognition().PostJSON(target+"?field=title", map[string]string{"value": "Ready"}).AssertSuccessfulPrecognition()
	c.PatchJSON(articlesPath+"/1", input("Old route", "1")).AssertStatus(http.StatusNotFound)
	c.PostJSON(target, map[string]any{"revision": "1", "values": map[string]bool{"active": true}}).
		AssertStatus(http.StatusUnprocessableEntity)
	c.PostJSON(target, input("Timeout", "1")).AssertStatus(http.StatusInternalServerError)
	c.PostJSON(target, map[string]any{"revision": "1", "values": map[string]any{}}).AssertOK().AssertJSONMissingPath("notification")
	c.PostJSON(target, input("Invalid", "1")).AssertStatus(http.StatusUnprocessableEntity).
		AssertJSONPath("errors.title", "Rejected")
	c.PostJSON(target, input("Changed", "0")).AssertStatus(http.StatusConflict)
	c.PostJSON("/office/work/3/save", input("Wrong", "1")).AssertStatus(http.StatusNotFound)
	a.denyUpdate = true
	c.PostJSON(target, input("Denied", "1")).AssertStatus(http.StatusForbidden)
	a.denyUpdate = false
	c.PostJSON(target, input("Changed", "1")).AssertOK().AssertJSONPath("location", "/office/work")
	c.PostJSON("/office/work/1/remove", map[string]string{}).AssertOK().AssertJSONPath("removed", "1")
	if removed != 1 || calls != 3 || a.writes != 0 {
		t.Fatalf("deleted=%d service=%d native=%d", removed, calls, a.writes)
	}
	c.Get("/office/work/1/change").AssertOK().AssertProp("record.values.title", "Draft")
	c.PostJSON(activatePath, map[string]any{"revision": "1", "confirmed": true}).AssertOK()
	if calls != 3 || a.writes != 1 {
		t.Fatal("the panel service must not replace the record action writer")
	}
}

func TestTypedPanelOperations(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Presentation.LazyDetail = true
	res.Fields[0].HideOnIndex = true
	var created, deleted int
	first := article{ID: 1, Name: "From service", Revision: 9, TeamID: 1}
	res.Handlers = flint.ResourceHandlers[article]{
		List: func(_ context.Context, _ resource.Query) (datagrid.Page[article], error) {
			return datagrid.Page[article]{Rows: []article{first}, Page: 1, PageSize: 10, Total: 1}, nil
		},
		Show: func(_ context.Context, row article) (article, error) { row.Name = "View"; return row, nil },
		CreateForm: func(context.Context, resource.Record) (map[string]any, error) {
			return map[string]any{"title": "Default"}, nil
		},
		EditForm: func(context.Context, resource.Record) (map[string]any, error) {
			return map[string]any{"title": "Custom"}, nil
		},
		Create: func(_ context.Context, row article) error {
			if row.Name != "New" {
				t.Fatalf("row=%v", row)
			}
			created++
			return nil
		},
		Delete: func(_ context.Context, row article) error {
			if row.ID != 1 || row.Revision != 1 {
				t.Fatalf("row=%v", row)
			}
			deleted++
			return nil
		},
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	c.Get(articlesPath).AssertOK().AssertPropMissing("rows.0.values.title")
	first.ID = 3
	c.Get(articlesPath).AssertStatus(http.StatusNotFound)
	first.ID = 1
	c.Get(articlesPath+"/1/view").AssertOK().AssertProp("record.values.title", "View").AssertPropMissing("record.detailUrl")
	c.Get(articlesPath+"/create").AssertOK().AssertProp("initialValues.title", "Default")
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("record.values.title", "Custom")
	c.PostJSON(articlesPath, map[string]any{"values": map[string]string{"title": "New"}}).AssertOK()
	c.DeleteJSON(articlesPath+"/1", map[string]string{"revision": "0"}).AssertStatus(http.StatusConflict)
	c.DeleteJSON(articlesPath+"/1", map[string]string{"revision": "1"}).AssertOK()
	if created != 1 || deleted != 1 || a.writes != 0 {
		t.Fatalf("created=%d deleted=%d ORM=%d", created, deleted, a.writes)
	}
	c.Get(articlesPath + "/1/edit").AssertOK()
}

func TestPanelRoutePartsAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name, path, method, target string
		raw                        bool
	}{
		{"path", "/articles/{id}/save", "", "/office/articles/1/save", false},
		{"method", "", "POST", "/office/articles/1", false},
		{"handler", "", "", "/office/articles/1", true},
		{"http service", "/articles/{id}/save", "POST", "/office/articles/1/save", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &articleActions{}
			res := withOptions(a.definition(), a.options())
			res.Fields[0] = fields.Text("title", "Title", fields.Column("name"), fields.Editable(), fields.Precognition(rule.Max(16)))
			res.Routes.Update = flint.Route{Path: tc.path, Method: tc.method}
			var called int
			if tc.raw {
				res.Routes.Update.Handler = func(r *web.Request) *web.Response {
					if r.PathValue("id") != "1" {
						t.Fatal("missing id")
					}
					called++
					return web.JSON(map[string]string{"location": articlesPath})
				}
			}
			c := articleClient(t, flint.Model(res))
			seedActionArticles(t, c)
			c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("submitUrl", tc.target)
			body := map[string]any{"revision": "1", "values": map[string]string{"title": "Updated"}}
			if tc.method == "POST" {
				c.WithPrecognition().PostJSON(tc.target+"?field=title", map[string]string{"value": "Ready"}).AssertSuccessfulPrecognition()
				c.PostJSON(tc.target, body).AssertOK()
			} else {
				c.PatchJSON(tc.target, body).AssertOK()
			}
			if tc.raw {
				if called != 1 || a.writes != 0 {
					t.Fatalf("handler calls %d, native writes %d", called, a.writes)
				}
				c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("record.values.title", "Draft")
				c.PostJSON(massActivate, map[string]any{
					"records": []resource.RevisionedID{{ID: "1", Revision: "1"}}, "confirmed": true,
				}).AssertOK()
				if called != 1 || a.writes != 1 {
					t.Fatal("bulk action must keep its own writer")
				}
			} else {
				c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("record.values.title", "Updated")
			}
		})
	}
}

func TestPanelUpdateUsesValidatedCandidate(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.BeforeSave = func(_ context.Context, _ resource.Operation, row *article) error {
		row.Active = true
		return nil
	}
	var calls int
	res.Handlers.Update = func(_ context.Context, in flint.ResourceUpdate[article]) error {
		calls++
		active, ok := in.Values["active"].(bool)
		if !in.Candidate.Active || in.Original.Active || !ok || !active || in.Values["title"] != "" {
			t.Fatalf("service input differs from validated model: %#v", in)
		}
		return nil
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	body := map[string]any{"revision": "1", "values": map[string]string{"title": ""}}
	c.PatchJSON(articlesPath+"/1", body).AssertOK()
	if calls != 1 || a.writes != 0 {
		t.Fatalf("expected one service write, got %d service and %d model writes", calls, a.writes)
	}
}

func TestPanelShowKeepsCustomDetailValues(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	var deny bool
	var calls int
	res.Routes.Show.Authorize = func(*web.Request) error {
		if deny {
			return resource.ErrForbidden
		}
		return nil
	}
	res.DirectView = true
	res.Presentation.LazyDetail = true
	res.Fields[0].HideOnIndex = true
	res.Handlers.Show = func(_ context.Context, row article) (article, error) {
		calls++
		row.Name = "From service"
		return row, nil
	}
	res.Routes.List = flint.Route{Path: "/work"}
	navigation := flint.RecordNavigation(flint.RecordNavigationOptions{Resources: []string{"articles"}})
	c := articlePanelClient(t, nil, flint.Search(), flint.CRUD(flint.Model(res)), navigation)
	seedActionArticles(t, c)
	c.WithoutRedirects().Get("/office/navigation/records/articles/1").AssertRedirect(articlesPath + "/1/view")
	if calls != 0 {
		t.Fatal("search must delegate to the authorized route")
	}
	page := c.Get("/office/work").AssertOK().AssertPropMissing("rows.0.values.title")
	c.Get(page.Prop[string]("rows.0.detailUrl")).AssertOK().AssertJSONPath("values.title", "From service")
	c.Get(articlesPath+"/1/view").AssertOK().AssertProp("openRecord.values.title", "From service").
		AssertPropMissing("openRecord.detailUrl")
	deny = true
	before := calls
	c.Get(articlesPath + "/1/view").AssertStatus(http.StatusForbidden)
	c.Get(page.Prop[string]("rows.0.detailUrl")).AssertStatus(http.StatusForbidden)
	if calls != before {
		t.Fatal("denied detail reached the service")
	}
}

type panelTask struct {
	ID       int64
	Name     *string
	Active   bool
	Revision int64
}

func (*panelTask) TableName() string { return "articles" }

func TestPanelUpdateDistinguishesMissingClearedAndZero(t *testing.T) {
	t.Parallel()
	tasks := flint.Resource[panelTask]{
		Key: "tasks", Title: "Tasks", Concurrency: flint.Concurrency{RevisionColumn: "revision"},
		Scope: flint.AllRows[panelTask], Authorize: func(context.Context, resource.Operation, *panelTask) error { return nil },
		Fields: []flint.Field{
			fields.Text("title", "Title", fields.Column("name"), fields.Editable()),
			fields.Boolean("active", "Active", fields.Editable()),
		},
	}
	tasks.Routes.Update = flint.Route{Method: "POST", Path: "/tasks/{id}/save"}
	var changes []flint.ResourceUpdate[panelTask]
	tasks.Handlers.Update = func(_ context.Context, in flint.ResourceUpdate[panelTask]) error {
		changes = append(changes, in)
		return nil
	}
	c := articleClient(t, flint.Model(tasks))
	seedActionArticles(t, c)
	for _, values := range []map[string]any{{"active": false}, {"title": nil}, {"title": ""}} {
		c.PostJSON("/office/tasks/1/save", map[string]any{"revision": "1", "values": values}).AssertOK()
	}
	if len(changes) != 3 {
		t.Fatalf("expected three calls, got %d", len(changes))
	}
	active, present := changes[0].Values["active"].(bool)
	if _, ok := changes[0].Values["title"]; ok || !present || active || changes[0].Candidate.Name == nil {
		t.Fatal("missing title or false was lost")
	}
	if v, ok := changes[1].Values["title"].(*string); !ok || v != nil || changes[1].Candidate.Name != nil {
		t.Fatal("explicit clear was lost")
	}
	if v, ok := changes[2].Values["title"].(*string); !ok || v == nil || *v != "" {
		t.Fatal("missing or incorrect empty text in change values")
	}
	if v := changes[2].Candidate.Name; v == nil || *v != "" {
		t.Fatal("empty text became null")
	}
}
