package crud_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestTextToolUsesCurrentFormAccess(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	res.Fields[0] = fields.Text("title", "Title", fields.Editable(), fields.Column("name"),
		fields.MaxLength(5, fields.StrictLimit), fields.TextTool("dictation"))
	res.Fields[1].Update = true
	schema := resource.AllFields()
	res.AuthorizeFields = func(context.Context) (resource.FieldPolicy, error) { return schema, nil }
	res.AuthorizeRecordFields = func(_ context.Context, row article) (resource.FieldPolicy, error) {
		if row.ID == 2 {
			return resource.AllFields().DenyUpdate("title"), nil
		}
		return resource.AllFields(), nil
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	const tool = "resource.fields.0.textTool"
	c.Get(articlesPath).AssertOK().AssertPropMissing(tool)
	c.Get(articlesPath+"/create").AssertOK().AssertProp(tool, "dictation")
	c.Get(articlesPath+"/2/edit").AssertOK().AssertProp("record.values.title", "Draft").
		AssertProp("resource.fields.0.update", false).AssertPropMissing(tool)
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp(tool, "dictation").AssertPropMissing("resource.fields.0.component")
	schema = resource.AllFields().DenyCreate("title")
	c.Get(articlesPath + "/create").AssertOK().AssertPropMissing(tool)
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp(tool, "dictation")
	schema = resource.AllFields().Hide("title")
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("resource.fields.0.key", "active").
		AssertPropMissing(tool).AssertPropMissing("record.values.title")
	schema = resource.AllFields()
	input := func(title string) map[string]any {
		return map[string]any{"revision": "1", "values": map[string]string{"title": title}}
	}
	c.PatchJSON(articlesPath+"/2", input("Hello")).AssertStatus(http.StatusUnprocessableEntity).
		AssertJSONPath("errorCodes.title", "field_readonly")
	c.PatchJSON(articlesPath+"/1", input("Hello!")).AssertStatus(http.StatusUnprocessableEntity).
		AssertJSONPath("errorCodes.title", "field_too_long")
	c.Get(articlesPath+"/2/edit").AssertOK().AssertProp("record.values.title", "Draft")
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("record.values.title", "Draft")
	c.PatchJSON(articlesPath+"/1", input("Тест🌱")).AssertOK()
	c.Get(articlesPath+"/1/edit").AssertOK().AssertProp("record.values.title", "Тест🌱")
}
