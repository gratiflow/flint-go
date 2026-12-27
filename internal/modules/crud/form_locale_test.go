package crud_test

import (
	"context"
	"testing"

	"go.laravel.com/model"
	"go.laravel.com/validation"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestFormValidationReceivesPanelLocale(t *testing.T) {
	validate := func(ctx context.Context, _ article) (validation.Errors, error) {
		var problems validation.Errors
		problems.Add("Name", "invalid in "+flint.ActionLocale(ctx))
		return problems, nil
	}
	client := articleClient(t, flint.Model(flint.Resource[article]{
		Key: "articles", Title: "Articles", Concurrency: flint.Revision("revision"),
		Fields: []flint.Field{fields.Text("name", "Name", fields.Editable())},
		Scope:  flint.AllRows[article], Authorize: func(context.Context, resource.Operation, *article) error { return nil },
		ValidateCreate: validate, ValidateUpdate: validate,
	}))
	if err := model.Create(client.Context(), &article{Name: "Initial", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	const path = "/office/articles"
	values := map[string]string{"name": "Rejected"}
	for _, tc := range []struct{ header, want string }{
		{"ru", "ru"}, {"pt-BR", "pt-BR"}, {"not_a_locale", "en"}, {"", "en"},
	} {
		t.Run(tc.want+"/"+tc.header, func(t *testing.T) {
			browser := client.WithHeader("X-Flint-Locale", tc.header)
			browser.PostJSON(path, map[string]any{"values": values}).
				AssertUnprocessable().AssertJSONPath("errors.name", "invalid in "+tc.want)
			browser.PatchJSON(path+"/1", map[string]any{"revision": "1", "values": values}).
				AssertUnprocessable().AssertJSONPath("errors.name", "invalid in "+tc.want)
		})
	}
}
