package laravelmodel //nolint:testpackage // Check action registration and partial input before HTTP projection.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func resolvedTestAction() FormActionSpec[specRecord, cancelInput] {
	return FormAction[specRecord, cancelInput]("share", "Share").Authorize(specPolicy).Writes("notes").
		Fields(fields.Text("reason", "Reason", fields.Component("CustomInput")), fields.Password("details", "Password"),
			fields.Boolean("notify", "Notify"), fields.Integer("quantity", "Quantity"),
			fields.MultiSelect("recipients", "Recipients", []resource.Choice{
				{Value: "one", Label: "One"}, {Value: "two", Label: "Private"},
			})).
		Handle(func(context.Context, specRecord, cancelInput) (map[string]any, error) { return nil, nil })
}

func TestActionFormRegistration(t *testing.T) {
	t.Parallel()
	s := actionSpecStore(t)
	spec := resolvedTestAction()
	type resolver = ActionFormResolver[specRecord, cancelInput]
	noOp := func(context.Context, ActionFormInput[specRecord, cancelInput]) (ActionFormState, error) {
		return ActionFormState{}, nil
	}
	for _, r := range []resolver{
		{},
		{Resolve: noOp, Handler: func(*web.Request) *web.Response { return nil }},
		{Resolve: noOp, Dependencies: []string{"details"}},
		{Resolve: noOp, Dependencies: []string{"wrong"}},
		{Resolve: noOp, Dependencies: []string{"notify", "notify"}},
		{Resolve: noOp, ChoiceFields: []string{"notify"}},
		{Resolve: noOp, ChoiceFields: []string{"recipients", "recipients"}},
	} {
		if _, err := spec.ResolveForm(r).bindAction(s); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	if _, err := spec.AllowBulk().ResolveForm(resolver{Resolve: noOp}).bindAction(s); err == nil {
		t.Fatal("bulk resolution allowed")
	}
	if _, err := CompileMapActionFields([]resource.Field{fields.ForAction(fields.Text("reason", "Reason"))}, true); err == nil {
		t.Fatal("collection action reused a record field")
	}
}

func TestActionFormDraft(t *testing.T) {
	t.Parallel()
	s := actionSpecStore(t)
	type input = ActionFormInput[specRecord, cancelInput]
	var seen input
	state := ActionFormState{Choices: map[string][]ActionFormChoice{"recipients": {{Value: "one", Label: "One"}}}}
	deps := []string{"reason", "quantity", "notify"}
	spec := resolvedTestAction().ResolveForm(ActionFormResolver[specRecord, cancelInput]{
		Dependencies: deps, ChoiceFields: []string{"recipients"},
		Resolve: func(_ context.Context, in input) (ActionFormState, error) { seen = in; return state, nil },
	})
	deps[0] = "details"
	s.options.Actions = []RecordAction[specRecord]{spec}
	if err := s.bindRecordActions(); err != nil {
		t.Fatal(err)
	}
	a := s.recordAction("share")
	public := a.publicInfo().Form
	if !s.descriptor.HasActionFormState || !slices.Equal(s.descriptor.ActionComponents, []string{"CustomInput"}) ||
		public.Dependencies[0] != "reason" || len(public.Choices) != 0 {
		t.Fatalf("metadata %+v", public)
	}
	public.Dependencies[0] = "details"
	req := ActionFormRequest{Changed: "reason", Values: map[string]json.RawMessage{
		"reason": []byte(`""`), "quantity": []byte("0"), "notify": []byte("false"), "recipients": []byte(`["two"]`),
	}}
	result, err := a.resolve(t.Context(), specRecord{ID: 1}, req)
	if err != nil || result.Errors["recipients"] != "" || len(seen.Values) != 4 ||
		seen.Values["reason"] != "" || seen.Values["notify"] != any(false) ||
		seen.Input.Quantity == nil || *seen.Input.Quantity != 0 || !slices.Equal(seen.Input.Recipients.V, []string{"two"}) {
		t.Fatalf("draft %+v, result %+v, error %v", seen, result, err)
	}
	req.Values = map[string]json.RawMessage{"quantity": []byte("null")}
	if _, err := a.resolve(t.Context(), specRecord{}, req); err != nil {
		t.Fatal(err)
	}
	if v, ok := seen.Values["quantity"]; !ok || v != nil || len(seen.Values) != 1 || seen.Input.Quantity != nil {
		t.Fatalf("lost null: %+v", seen)
	}
	state.Values = map[string]any{"recipients": []string{"one", "two"}}
	open, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{})
	if err != nil || !reflect.DeepEqual(open.Values["recipients"], []string{"one"}) {
		t.Fatalf("unexpected defaults for hidden choices: %+v, %v", open, err)
	}
	req.Changed = "details"
	if _, err := a.resolve(t.Context(), specRecord{}, req); !errors.Is(err, resource.ErrInvalidQuery) {
		t.Fatal(err)
	}
	if err := a.validateSubmittedState(t.Context(), specRecord{}, ActionRequest{Values: map[string]any{
		"details": "secret", "recipients": []string{"one", "two"},
	}}); err == nil || seen.Input.Details != "" || !seen.Submitting {
		t.Fatalf("invalid submission: %v, %+v", err, seen)
	}
	for _, bad := range []ActionFormState{
		{},
		{Values: map[string]any{"details": "secret"}, Choices: state.Choices},
		{Choices: map[string][]ActionFormChoice{"recipients": {{Value: "other", Label: "Other"}}}},
		{Choices: map[string][]ActionFormChoice{"recipients": {{Value: "one", Label: "A"}, {Value: "one", Label: "B"}}}},
		{Errors: map[string]string{"bogus": "No"}, Choices: state.Choices},
	} {
		state = bad
		if _, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestActionFormHandlerFailsClosed(t *testing.T) {
	t.Parallel()
	r := web.NewRequest(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/test", nil))
	for _, response := range []*web.Response{
		nil, web.Abort(http.StatusBadRequest), web.JSON(nil), web.JSON(map[string]bool{"changed": true}),
	} {
		resolver := ActionFormResolver[specRecord, cancelInput]{Handler: func(*web.Request) *web.Response { return response }}
		for _, req := range []*web.Request{nil, r} {
			if _, err := resolver.call(t.Context(), req, ActionFormInput[specRecord, cancelInput]{}); err == nil {
				t.Fatalf("accepted %v", response)
			}
		}
	}
}

func TestActionFormWireValuesAndClear(t *testing.T) {
	t.Parallel()
	type input struct {
		Number int64
		Note   string
	}
	const number = int64(9007199254740993)
	initial := map[string]any{"number": number}
	spec := FormEffectAction[specRecord, input]("test", "Test").Authorize(specPolicy).
		Fields(fields.Integer("number", "Number"), fields.Text("note", "Note")).
		ResolveForm(ActionFormResolver[specRecord, input]{
			Resolve: func(_ context.Context, in ActionFormInput[specRecord, input]) (ActionFormState, error) {
				if in.Input.Note != "" || len(in.Values) != 0 {
					t.Fatal("undeclared dependency disclosed")
				}
				return ActionFormState{Values: initial, Clear: []string{"note"}}, nil
			},
		}).Handle(func(context.Context, specRecord, input) (resource.ActionEffect, error) {
		return resource.ActionEffect{}, nil
	})
	a, err := spec.bindAction(actionSpecStore(t))
	if err != nil {
		t.Fatal(err)
	}
	state, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{})
	if err != nil || state.Values["number"] != "9007199254740993" || initial["number"] != number {
		t.Fatalf("values %+v: %v", state, err)
	}
	for _, request := range []ActionRequest{
		{Raw: map[string]json.RawMessage{"note": json.RawMessage(`"old"`)}},
		{Values: map[string]any{"note": "old"}},
	} {
		if err := a.validateSubmittedState(t.Context(), specRecord{}, request); err == nil {
			t.Fatal("accepted cleared input")
		}
	}
	if err := a.validateSubmittedState(t.Context(), specRecord{}, ActionRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestActionFormMultiSelectBounds(t *testing.T) {
	t.Parallel()
	choices := []resource.Choice{{Value: "one", Label: "One"}, {Value: "two", Label: "Two"}}
	source := fields.MultiSelect("recipients", "Recipients", choices, fields.MinItems(1))
	control := fields.ForAction(source, fields.MaxItems(1))
	form, _, err := compileActionInput(reflect.TypeFor[cancelInput](), true, []resource.Field{control}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, keys := range [][]string{{}, {"one"}, {"one", "two"}} {
		raw, encodeErr := json.Marshal(keys)
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		_, direct := form.decodeActionPayload(map[string]any{"recipients": keys}, nil)
		_, wire := form.decodeActionPayload(nil, map[string]json.RawMessage{"recipients": raw})
		if (direct == nil) != (i == 1) || (wire == nil) != (i == 1) {
			t.Errorf("items %d: direct=%v, wire=%v", i, direct, wire)
		}
	}
	for _, raw := range []string{"[]", "[ ]", "[\n\t]"} {
		req := ActionFormRequest{Values: map[string]json.RawMessage{"recipients": json.RawMessage(raw)}}
		if req.hasValue("recipients") {
			t.Errorf("treated empty list %q as selected", raw)
		}
	}
}

func TestActionFormPartialSelection(t *testing.T) {
	t.Parallel()
	choices := []resource.Choice{{Value: "one", Label: "One"}, {Value: "two", Label: "Two"}, {Value: "three", Label: "Three"}}
	control := fields.MultiSelect("recipients", "Recipients", choices, fields.MinItems(2), fields.MaxItems(2))
	selected := []string{"one"}
	spec := resolvedTestAction().Fields(control).ResolveForm(ActionFormResolver[specRecord, cancelInput]{
		Dependencies: []string{"recipients"},
		Resolve: func(context.Context, ActionFormInput[specRecord, cancelInput]) (ActionFormState, error) {
			return ActionFormState{Values: map[string]any{"recipients": selected}}, nil
		},
	})
	a, err := spec.bindAction(actionSpecStore(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{}); err != nil {
		t.Fatalf("open: %v", err)
	}
	req := ActionFormRequest{Changed: "recipients", Values: map[string]json.RawMessage{"recipients": json.RawMessage(`["one"]`)}}
	if _, err := a.resolve(t.Context(), specRecord{}, req); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if _, err := a.prepare(nil, req.Values); err == nil {
		t.Fatal("accepted incomplete submission")
	}
	selected = []string{"one", "two", "three"}
	if _, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{}); err == nil {
		t.Fatal("accepted excessive defaults")
	}
	req.Values["recipients"] = json.RawMessage(`["one","two","three"]`)
	if _, err := a.resolve(t.Context(), specRecord{}, req); err == nil {
		t.Fatal("accepted excessive draft")
	}
}

func TestActionFormPartialRepeater(t *testing.T) {
	t.Parallel()
	type item struct {
		Name string `json:"name"`
	}
	type input struct{ Items db.JSON[[]item] }
	spec := FormEffectAction[specRecord, input]("test", "Test").Authorize(specPolicy).
		Fields(fields.JSONRepeater[item]("items", "Items", []resource.Field{
			fields.Text("name", "Name", fields.Required(), fields.MaxLength(3, fields.StrictLimit)),
		})).
		ResolveForm(ActionFormResolver[specRecord, input]{
			Dependencies: []string{"items"},
			Resolve: func(context.Context, ActionFormInput[specRecord, input]) (ActionFormState, error) {
				return ActionFormState{Values: map[string]any{"items": []item{{}}}}, nil
			},
		}).Handle(func(context.Context, specRecord, input) (resource.ActionEffect, error) {
		return resource.ActionEffect{}, nil
	})
	a, err := spec.bindAction(actionSpecStore(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.resolve(t.Context(), specRecord{}, ActionFormRequest{}); err != nil {
		t.Fatalf("open: %v", err)
	}
	req := ActionFormRequest{Changed: "items", Values: map[string]json.RawMessage{"items": json.RawMessage(`[{"name":""}]`)}}
	if _, err := a.resolve(t.Context(), specRecord{}, req); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if _, err := a.prepareEffect(nil, req.Values); err == nil {
		t.Fatal("accepted incomplete row")
	}
	req.Values["items"] = json.RawMessage(`[{"name":"long"}]`)
	if _, err := a.resolve(t.Context(), specRecord{}, req); err == nil {
		t.Fatal("lost nested length limit")
	}
	req.Values["items"] = json.RawMessage(`[{"name":"ok"}]`)
	if _, err := a.prepareEffect(nil, req.Values); err != nil {
		t.Fatalf("valid submit: %v", err)
	}
}
