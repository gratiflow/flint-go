package crud_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

type approvalInput struct {
	Title, Decision string
}

func TestActionFormResolution(t *testing.T) {
	const resolve = articlesPath + "/action-forms/approve"
	const submit = articlesPath + "/1/actions/approve"
	a := &articleActions{denyUpdate: true}
	res := withOptions(a.definition(), a.options())
	res.Routes.List = flint.Route{Path: "/work"}
	res.Routes.Update = flint.Route{Method: http.MethodPost, Path: "/articles/{id}/save"}
	var hide, block, disabled bool
	var reads, submissions int
	res.AuthorizeRecordFields = func(context.Context, article) (resource.FieldPolicy, error) {
		if hide {
			return resource.AllFields().Hide("title"), nil
		}
		return resource.AllFields(), nil
	}
	action := flint.FormAction[article, approvalInput]("approve", "Approve").
		AuthorizeIndependently(a.policy).Available(func(context.Context, article) string {
		if block {
			return "Unavailable"
		}
		return ""
	}).
		Fields(fields.ForAction(res.Fields[0], fields.TextTool("dictation")),
			fields.DynamicSelect("decision", "Decision", fields.Required())).
		ResolveForm(flint.ActionFormResolver[article, approvalInput]{
			Dependencies: []string{"title"}, ChoiceFields: []string{"decision"},
			Resolve: func(_ context.Context, in flint.ActionFormInput[article, approvalInput]) (flint.ActionFormState, error) {
				if in.Submitting {
					submissions++
				} else {
					reads++
				}
				state := flint.ActionFormState{Choices: map[string][]flint.ActionFormChoice{
					"decision": {{Value: "yes", Label: "Yes", Disabled: disabled, Reason: "Restricted"}},
				}}
				if in.Changed == "" && !in.Submitting {
					state.Values = map[string]any{"title": in.Record.Name}
				}
				if in.Input.Title == "reset" {
					state.Clear = []string{"decision"}
				}
				if in.Input.Title == "wrong" {
					state.Errors = map[string]string{"title": "Choose a different title."}
				}
				return state, nil
			},
		}).Writes("active").Handle(func(ctx context.Context, row article, _ approvalInput) (map[string]any, error) {
		return a.activate(ctx, row)
	})
	res.Actions = []flint.RecordAction[article]{action}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	c.Get("/office/work").AssertOK().AssertProp("recordActions.0.form.resolveUrl", resolve).
		AssertProp("recordActions.0.form.fields.0.textTool", "dictation").AssertPropMissing("resource.fields.0.textTool").
		AssertProp("recordActions.0.form.dependencies.0", "title").AssertProp("recordActions.0.form.choiceFields.0", "decision").
		AssertPropMissing("recordActions.0.form.choices")
	if reads != 0 {
		t.Fatal("listing resolved a form")
	}
	for _, tc := range []struct {
		id, rev string
		status  int
	}{{"3", "1", 404}, {"1", "0", 409}, {"1", "", 400}} {
		c.PostJSON(resolve, map[string]string{"id": tc.id, "revision": tc.rev}).AssertStatus(tc.status)
	}
	open := map[string]any{"id": "1", "revision": "1"}
	valid := map[string]any{"revision": "1", "values": map[string]string{"decision": "yes"}}
	a.denyAction = true
	c.PostJSON(resolve, open).AssertStatus(http.StatusForbidden)
	a.denyAction = false
	block = true
	c.PostJSON(resolve, open).AssertStatus(http.StatusConflict)
	block = false
	if reads != 0 {
		t.Fatal("resolver saw an unauthorized or stale record")
	}
	invalid := map[string]any{"decision": "forged"}
	c.PostJSON(submit, map[string]any{"revision": "1", "values": invalid}).AssertStatus(http.StatusUnprocessableEntity).
		AssertJSONPath("errors.decision", "Select an available option.")
	ctx := flint.WithPrincipal(c.Context(), articleEditor())
	_, err := flint.From(ctx).Records().RunAction(ctx, "articles", "1", "approve",
		resource.ActionCommand{Revision: "1", Values: invalid})
	if _, ok := errors.AsType[*resource.ValidationError](err); !ok {
		t.Fatalf("direct action: %v", err)
	}
	c.PostJSON(resolve, open).AssertOK().AssertJSONPath("values.title", "Draft").AssertJSONPath("choices.decision.0.value", "yes")
	c.PostJSON(resolve, map[string]any{
		"id": "1", "revision": "1", "changed": "title",
		"values": map[string]string{"title": "reset", "decision": "yes"},
	}).
		AssertOK().AssertJSONPath("clear.0", "decision")
	disabled = true
	c.PostJSON(resolve, map[string]any{
		"id": "1", "revision": "1", "changed": "title",
		"values": map[string]string{"decision": "yes"},
	}).
		AssertOK().AssertJSONPath("choices.decision.0.disabled", true).AssertJSONMissingPath("errors.decision")
	c.PostJSON(submit, valid).AssertStatus(http.StatusUnprocessableEntity)
	disabled = false
	for _, title := range []string{"wrong", "reset"} {
		c.PostJSON(submit, map[string]any{"revision": "1", "values": map[string]string{"decision": "yes", "title": title}}).
			AssertStatus(http.StatusUnprocessableEntity)
	}
	hide = true
	c.Get("/office/work").AssertOK().AssertPropMissing("recordActions")
	c.PostJSON(resolve, open).AssertStatus(http.StatusForbidden)
	c.PostJSON(submit, valid).AssertStatus(http.StatusForbidden)
	hide = false
	if a.calls != 0 || a.writes != 0 || reads != 3 || submissions != 5 {
		t.Fatalf("before submit: calls %d, writes %d, reads %d, checks %d", a.calls, a.writes, reads, submissions)
	}
	c.PostJSON(submit, valid).AssertOK()
	c.PostJSON(resolve, open).AssertStatus(http.StatusConflict)
	c.PostJSON(submit, valid).AssertStatus(http.StatusConflict)
	if a.calls != 1 || a.writes != 1 || reads != 3 || submissions != 6 {
		t.Fatalf("calls %d, writes %d, reads %d, checks %d", a.calls, a.writes, reads, submissions)
	}
}

func TestActionFormNativeEffect(t *testing.T) {
	a := &articleActions{}
	res := withOptions(a.definition(), a.options())
	type input struct{ Secret, Name string }
	var calls, effects int
	res.Actions = []flint.RecordAction[article]{
		flint.FormEffectAction[article, input]("send", "Send").Authorize(a.policy).
			Fields(fields.Text("name", "Name"), fields.Password("secret", "Password")).
			ResolveForm(flint.ActionFormResolver[article, input]{
				Dependencies: []string{"name"},
				Handler: func(r *web.Request) *web.Response {
					in, ok := flint.ActionFormInputFrom[article, input](r)
					if !ok || in.Record.ID != 1 || in.Input.Secret != "" || r.ContentLength != 0 || r.GetBody != nil {
						t.Fatal("unfiltered form input")
					}
					if _, present := in.Values["secret"]; present {
						t.Fatal("resolver received secret")
					}
					calls++
					if in.Input.Name == "denied" {
						return web.Abort(http.StatusForbidden)
					}
					if in.Submitting && in.Input.Name != "ok" {
						return web.JSON(flint.ActionFormState{Errors: map[string]string{"name": "Incorrect."}})
					}
					return web.JSON(flint.ActionFormState{Values: map[string]any{"name": in.Record.Name}})
				},
			}).Handle(func(_ context.Context, _ article, params input) (flint.ActionEffect, error) {
			if params.Secret != "private" {
				t.Fatal("execution lost a declared input")
			}
			effects++
			return flint.ActionEffect{Notice: "Done"}, nil
		}),
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	const resolve = articlesPath + "/action-forms/send"
	c.PostJSON(resolve, map[string]any{"id": "1", "revision": "1", "values": map[string]string{"secret": "private"}}).
		AssertStatus(http.StatusBadRequest)
	c.PostJSON(resolve, map[string]string{"id": "1", "revision": "1"}).AssertOK().AssertJSONPath("values.name", "Draft")
	for _, tc := range []struct {
		name   string
		status int
	}{{"denied", 403}, {"bad", 422}, {"ok", 200}} {
		c.PostJSON(articlesPath+"/1/actions/send", map[string]any{
			"revision": "1",
			"values":   map[string]string{"secret": "private", "name": tc.name},
		}).AssertStatus(tc.status)
	}
	if calls != 4 || effects != 1 {
		t.Fatalf("calls %d effects %d", calls, effects)
	}
}
