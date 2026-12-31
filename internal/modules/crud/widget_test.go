package crud_test

import (
	"context"
	"net/http"
	"testing"

	"go.laravel.com/model"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/dashboard"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestWidgetLocalActionHTTP(t *testing.T) {
	a := &articleActions{}
	def := a.definition()
	def.Fields[1] = fields.Boolean("active", "Active", fields.Filterable())
	opts := a.options()
	const active crud.Key[bool] = "active"
	allowed := true
	releaseAction := flint.RowAction[article](flint.Action[article]("release", "Release").
		Authorize(a.policy).Writes("active").Handle(a.activate))
	page := flint.Page(flint.PageOptions{ID: "articles.desk", Title: "Desk", Path: "/desk", Authorize: func(*web.Request) error {
		if !allowed {
			return resource.ErrForbidden
		}
		return nil
	}, Widgets: []dashboard.Widget{
		dashboard.ResourceList("draft", "Draft").RequiredFilters(active.Set(false)).
			RowActions(releaseAction).
			WithoutBulkActions().From("articles"),
		dashboard.ResourceList("restricted", "Restricted").RequiredFilters(active.Set(false)).
			RowActions(releaseAction).From("articles"),
		dashboard.ResourceList("live", "Live").RequiredFilters(active.Set(true)).From("articles"),
	}})
	c := articlePanelClient(t, nil, flint.CRUD(flint.Model(withOptions(def, opts))), page)
	seedActionArticles(t, c)
	const draft = "/office/desk/_widgets/draft"
	const live = "/office/desk/_widgets/live"
	const release = "/1/actions/release"
	c.GetJSON(draft).AssertOK().AssertJSONPath("resource.url", draft).
		AssertJSONPath("requiredFilters.active", "false").AssertJSONMissingPath("filters.active").
		AssertJSONPath("total", 2).AssertJSONPath("rows.0.recordActions.0.url", draft+release).
		AssertJSONMissingPath("rows.0.recordActions.1").AssertJSONMissingPath("recordActions.0.bulkUrl")
	c.GetJSON(draft + "?filter.active=true").AssertStatus(http.StatusBadRequest)
	c.GetJSON(live).AssertOK().AssertJSONPath("total", 0)
	const restricted = "/office/desk/_widgets/restricted"
	c.GetJSON(restricted).AssertOK().AssertJSONPath("recordActions.1.bulkOnly", true).
		AssertJSONPath("recordActions.1.bulkUrl", restricted+"/bulk-actions/activate")
	c.GetJSON(draft + "?%66ilter.active=true").AssertStatus(http.StatusBadRequest)
	c.GetJSON(draft + "?filter.active=false&filter.active=false").AssertStatus(http.StatusBadRequest)
	input := map[string]any{"revision": "1", "confirmed": true}
	c.PostJSON(restricted+"/1/actions/activate", input).AssertStatus(http.StatusNotFound)
	c.PostJSON(articlesPath+release, input).AssertStatus(http.StatusNotFound)
	c.PostJSON(live+release, input).AssertStatus(http.StatusNotFound)
	c.PostJSON(draft+"/1/actions/activate", input).AssertStatus(http.StatusNotFound)
	c.PostJSON(draft+"/3/actions/release", input).AssertStatus(http.StatusNotFound)
	if a.calls != 0 || a.writes != 0 {
		t.Fatal("denied action ran")
	}
	c.PostJSON(draft+release, input).AssertOK().AssertJSONPath("committed", true).AssertJSONPath("location", draft)
	c.GetJSON(draft+"?view=~").AssertOK().AssertJSONPath("total", 1).AssertJSONPath("rows.0.id", "2")
	c.GetJSON(live).AssertOK().AssertJSONPath("total", 1).AssertJSONPath("rows.0.id", "1")
	c.PostJSON(draft+release, map[string]any{"revision": "2"}).AssertStatus(http.StatusNotFound)
	c.Get(draft + "/1/edit").AssertStatus(http.StatusNotFound)
	allowed = false
	c.PostJSON(draft+"/2/actions/release", input).AssertStatus(http.StatusForbidden)
	if a.calls != 1 || a.writes != 1 {
		t.Fatalf("calls=%d writes=%d", a.calls, a.writes)
	}
	c.Get(articlesPath).AssertOK().AssertProp("total", 2).AssertProp("rows.0.recordActions.0.key", "activate")
	c.PostJSON(articlesPath+"/2/actions/activate", input).AssertOK().AssertJSONMissingPath("committed")
	if a.writes != 2 {
		t.Fatal("ordinary resource action did not write")
	}
}

func TestWidgetBulkWithoutEdit(t *testing.T) {
	a := &articleActions{}
	def := a.definition()
	def.Fields[1] = fields.Boolean("active", "Active", fields.Filterable())
	def.BulkUpdates = []flint.BulkUpdate{{Key: "mark", Label: "Mark", Values: map[string]any{"title": "Marked"}}}
	opts := a.options()
	opts.AuthorizeEdit = func(_ context.Context, row article) error {
		if row.ID == 2 {
			return resource.ErrForbidden
		}
		return nil
	}
	minimum := crud.Scope("minimum", "Minimum", func(q *model.Builder[article], v int64) *model.Builder[article] {
		return q.WhereRaw("id > ?", v)
	})
	opts.Filters = []crud.Option[article]{crud.WithFilters(minimum)}
	opts.DefaultFilters = map[string]string{"active": "true", "minimum": "2"}
	page := flint.Page(flint.PageOptions{
		ID: "articles.desk", Title: "Desk", Path: "/desk", Authorize: func(*web.Request) error { return nil },
		Widgets: []dashboard.Widget{
			dashboard.ResourceList("bulk", "Bulk").WithoutTools(dashboard.EditTool).
				InitialFilters(crud.Key[bool]("active").Set(false), crud.Key[int64]("minimum").Set(0)).From("articles"),
			dashboard.ResourceList("defaults", "Defaults").From("articles"),
		},
	})
	c := articlePanelClient(t, nil, flint.CRUD(flint.Model(withOptions(def, opts))), page)
	seedActionArticles(t, c)
	const base = "/office/desk/_widgets/"
	const bulk = base + "bulk"
	const mark = bulk + "/bulk-update/mark"
	c.GetJSON(base+"defaults").AssertOK().AssertJSONPath("total", 0)
	c.GetJSON(base+"defaults?view=~").AssertOK().AssertJSONPath("total", 2)
	c.GetJSON(bulk).AssertOK().AssertJSONPath("total", 2).
		AssertJSONPath("filters.active", "false").AssertJSONPath("filters.minimum", "0").
		AssertJSONMissingPath("rows.0.editUrl").AssertJSONPath("rows.0.canBulkUpdate", true).
		AssertJSONMissingPath("rows.1.canBulkUpdate").AssertJSONPath("bulkUpdates.0.url", mark)
	c.Get(bulk + "/1/edit").AssertStatus(http.StatusNotFound)
	c.PostJSON(mark, map[string]any{"records": []resource.RevisionedID{{ID: "1", Revision: "1"}}}).
		AssertOK().AssertJSONPath("committed", true)
	c.GetJSON(bulk).AssertOK().AssertJSONPath("rows.0.values.title", "Marked").AssertJSONPath("rows.1.values.title", "Draft")
}

func TestWidgetRequiredFilterLabels(t *testing.T) {
	a := &articleActions{}
	def := a.definition()
	def.Fields[0] = fields.Select("title", "Status", []resource.Choice{
		{Value: "Draft", Label: "Awaiting review"}, {Value: "Done", Label: "Completed"},
	}, fields.Column("name"), fields.Filterable(), fields.Labels(map[string]string{"ru": "Статус"}))
	def.Fields[1] = fields.Boolean("active", "Active", fields.Filterable())
	opts := a.options()
	opts.Actions = nil
	minimum := crud.Scope("minimum", "Minimum", func(q *model.Builder[article], v int64) *model.Builder[article] {
		return q.WhereRaw("id > ?", v)
	}).WithLabels(map[string]string{"ru": "Минимум"})
	opts.Filters = []crud.Option[article]{crud.WithFilters(minimum)}
	page := flint.Page(flint.PageOptions{
		ID: "articles.desk", Title: "Desk", Path: "/desk", Authorize: func(*web.Request) error { return nil },
		Widgets: []dashboard.Widget{
			dashboard.ResourceList("queue", "Queue").RequiredFilters(
				crud.Key[string]("title").Set("Draft"), crud.Key[int64]("minimum").Set(0),
			).From("articles"),
			dashboard.ResourceList("all", "All").From("articles"),
		},
	})
	locale := flint.Locale(flint.LocaleOptions{Messages: map[string]map[string]string{
		"ru": {"Awaiting review": "На проверке", "Status": "Общий статус", "Queue": "Очередь", "Desk": "Заказы"},
	}})
	c := articlePanelClient(t, nil, flint.CRUD(flint.Model(withOptions(def, opts))), page, locale)
	c.Command("migrate --force").AssertSuccessful()
	seedActionArticles(t, c)
	c.Get("/office/desk").AssertOK().AssertProp("page.title", "Desk").AssertProp("page.titles.ru", "Заказы").
		AssertProp("widgetPage.widgets.0.title", "Queue").AssertProp("widgetPage.widgets.0.titles.ru", "Очередь")
	c.PostJSON("/office/locale", map[string]string{"locale": "ru"}).AssertOK()
	c.Get("/office/desk").AssertOK().AssertProp("page.title", "Заказы").AssertProp("page.sourceTitle", "Desk").
		AssertPropMissing("page.titles.en").AssertProp("widgetPage.widgets.0.title", "Очередь").
		AssertProp("widgetPage.widgets.0.sourceTitle", "Queue").AssertPropMissing("widgetPage.widgets.0.titles.en")
	c.GetJSON("/office/desk/_widgets/queue").AssertOK().AssertJSONPath("total", 2).
		AssertJSONPath("requiredFilters.title", "Draft").AssertJSONPath("requiredFilters.minimum", "0").
		AssertJSONPath("requiredFilterLabels.title.label", "Status").
		AssertJSONPath("requiredFilterLabels.title.labels.ru", "Статус").
		AssertJSONPath("requiredFilterLabels.title.choice.label", "Awaiting review").
		AssertJSONPath("requiredFilterLabels.title.choice.labels.ru", "На проверке").
		AssertJSONMissingPath("requiredFilterLabels.title.choice.value").AssertJSONMissingPath("requiredFilterLabels.title.choices").
		AssertJSONPath("requiredFilterLabels.minimum.label", "Minimum").
		AssertJSONPath("requiredFilterLabels.minimum.labels.ru", "Минимум").
		AssertJSONMissingPath("requiredFilterLabels.minimum.choice").AssertJSONMissingPath("requiredFilterLabels.active").
		AssertJSONPath("resource.filters.0.key", "active").AssertJSONMissingPath("resource.filters.1")
	c.WithHeader("X-Flint-Locale", "ru").GetJSON("/office/desk/_widgets/all").AssertOK().
		AssertJSONPath("resource.filters.0.key", "title").
		AssertJSONPath("resource.filters.0.labels.ru", "Статус").
		AssertJSONPath("resource.filters.0.choices.0.label", "На проверке").
		AssertJSONPath("resource.filters.0.choices.0.sourceLabel", "Awaiting review").
		AssertJSONMissingPath("resource.filters.0.choices.0.labels.en").
		AssertJSONPath("resource.filters.0.choices.0.value", "Draft")
	c.WithHeader("X-Flint-Locale", "ru").GetJSON("/office/desk/_widgets/queue").AssertOK().
		AssertJSONPath("requiredFilterLabels.title.choice.label", "На проверке").
		AssertJSONPath("requiredFilterLabels.title.choice.sourceLabel", "Awaiting review").
		AssertJSONMissingPath("requiredFilterLabels.title.choice.labels.en")
}
