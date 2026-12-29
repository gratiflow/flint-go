package crud_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestIndependentActionsDoNotGrantEditing(t *testing.T) {
	a := &articleActions{denyUpdate: true}
	res := withOptions(a.definition(), a.options())
	res.AuthorizeEdit = nil
	policy := res.Authorize
	res.Authorize = func(ctx context.Context, op resource.Operation, row *article) error {
		if op == resource.List && row != nil && row.ID == 2 || op == resource.Delete {
			return resource.ErrForbidden
		}
		return policy(ctx, op, row)
	}
	var effects, loads int
	var hide, denySend bool
	res.AuthorizeRecordFields = func(context.Context, article) (resource.FieldPolicy, error) {
		if hide {
			return resource.AllFields().DenyUpdate("active"), nil
		}
		return resource.AllFields(), nil
	}
	type input struct{ Template string }
	res.Actions = []flint.RecordAction[article]{
		flint.Action[article]("activate", "Activate").AuthorizeIndependently(a.policy).Writes("active").Handle(a.activate),
		flint.FormEffectAction[article, input]("send", "Send").AuthorizeIndependently(func(_ context.Context, row article) error {
			if denySend || row.ID != 1 {
				return resource.ErrForbidden
			}
			return nil
		}).Fields(fields.DynamicSelect("template", "Template", fields.Required())).
			ChoiceLoader("template", func(context.Context, string) ([]resource.Choice, error) {
				loads++
				return []resource.Choice{{Value: "one", Label: "One"}}, nil
			}).Handle(func(context.Context, article, input) (flint.ActionEffect, error) {
			effects++
			return flint.ActionEffect{Notice: "Sent"}, nil
		}),
		renameAction(a.policy),
	}
	c := articleClient(t, flint.Model(res))
	seedActionArticles(t, c)
	c.Get(articlesPath).AssertOK().AssertPropMissing("rows.0.editUrl").
		AssertProp("rows.0.recordActions.0.url", activatePath).
		AssertProp("rows.0.recordActions.1.url", articlesPath+"/1/actions/send").
		AssertPropMissing("rows.0.recordActions.2").AssertPropMissing("rows.1.recordActions.0")
	req := map[string]any{"revision": "1"}
	c.PatchJSON(articlesPath+"/1", map[string]any{"revision": "1", "values": map[string]string{"title": "No"}}).
		AssertStatus(http.StatusForbidden)
	c.DeleteJSON(articlesPath+"/1", req).AssertStatus(http.StatusForbidden)
	c.PostJSON(articlesPath+"/2/actions/activate", req).AssertStatus(http.StatusForbidden)
	c.PostJSON(articlesPath+"/1/actions/rename", req).AssertStatus(http.StatusForbidden)
	c.PostJSON(articlesPath+"/3/actions/activate", req).AssertStatus(http.StatusNotFound)
	c.PostJSON(activatePath, map[string]string{"revision": "0"}).AssertStatus(http.StatusConflict)
	a.denyAction = true
	c.PostJSON(activatePath, req).AssertStatus(http.StatusForbidden)
	a.denyAction = false
	hide = true
	c.PostJSON(activatePath, req).AssertStatus(http.StatusForbidden)
	hide = false
	if a.calls != 0 || a.writes != 0 {
		t.Fatal("denied action ran")
	}
	const choices = articlesPath + "/actions/send/choices?field=template"
	c.Get(choices).AssertStatus(http.StatusForbidden)
	c.Get(choices + "&id=2").AssertStatus(http.StatusForbidden)
	c.Get(choices + "&id=1").AssertOK()
	if loads != 1 {
		t.Fatalf("choice calls %d", loads)
	}
	const send = articlesPath + "/1/actions/send"
	payload := map[string]any{"revision": "1", "values": map[string]string{"template": "one"}}
	denySend = true
	c.PostJSON(send, payload).AssertStatus(http.StatusForbidden)
	denySend = false
	c.PostJSON(send, payload).AssertOK()
	a.extraOutput = true
	c.PostJSON(activatePath, req).AssertStatus(http.StatusUnprocessableEntity)
	a.extraOutput = false
	c.PostJSON(activatePath, req).AssertOK()
	if effects != 1 || a.writes != 1 {
		t.Fatalf("effects %d writes %d", effects, a.writes)
	}
	c.Get(articlesPath).AssertOK().AssertProp("rows.0.values.active", true).AssertProp("rows.0.values.title", "Draft").
		AssertPropMissing("rows.0.editUrl")
}
