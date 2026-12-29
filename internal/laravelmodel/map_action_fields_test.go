package laravelmodel //nolint:testpackage // Check all three private input compilers against the same fields.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestMapActionFields(t *testing.T) {
	choices := []resource.Choice{{Value: "a", Label: "A"}, {Value: "b", Label: "B"}}
	for _, collection := range []bool{false, true} {
		controls := []resource.Field{
			fields.Select("one", "One", choices, fields.Required()),
			fields.MultiSelect("many", "Many", choices, fields.Required()),
			fields.MultiSelect("clear", "Clear", choices),
			fields.Password("secret", "Secret", fields.Required()),
		}
		if collection {
			controls[1].CollectionAsSlice = true
			controls[2].CollectionAsSlice = true
			controls = append(controls, fields.MultiSelect("legacy", "Legacy", choices))
		}
		input, err := CompileMapActionFields(controls, collection)
		if err != nil {
			t.Fatal(err)
		}
		form := input.Form()
		if len(form.Choices["one"]) != 2 || len(form.Choices["many"]) != 2 ||
			form.Choices["many"][1].Label != "B" || form.Fields[3].Read || len(form.InitialValues) != 0 {
			t.Fatalf("unexpected form %+v", form)
		}
		form.Choices["one"][0].Value = "stale"
		if input.Form().Choices["one"][0].Value != "a" {
			t.Fatal("mutated compiled choices")
		}
		raw := map[string]json.RawMessage{
			"one": []byte(`"a"`), "many": []byte(`["b","a"]`),
			"clear": []byte(`[]`), "secret": []byte(`" new "`),
		}
		want := map[string]any{"one": "a", "many": []string{"b", "a"}, "clear": []string{}, "secret": " new "}
		if collection {
			if form.Fields[4].Kind != resource.Select {
				t.Fatal("legacy must accept a single key")
			}
			raw["legacy"] = []byte(`"b"`)
			want["legacy"] = "b"
		}
		got, err := input.Decode(raw)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("decoded = %#v, %v", got, err)
		}
		checkInvalidActionValues(t, input, raw, collection)
	}
}

func checkInvalidActionValues(t *testing.T, input MapActionFields, raw map[string]json.RawMessage, collection bool) {
	t.Helper()
	for key, invalid := range map[string][]string{
		"one":    {`"retired"`, `""`, `null`, `["a"]`},
		"many":   {`["a","a"]`, `["retired"]`, `[]`, `"a"`, `null`},
		"secret": {`""`, `"  "`, `null`, `false`},
		"legacy": {`["a"]`, `"a,b"`},
	} {
		if key == "legacy" && !collection {
			continue
		}
		old := raw[key]
		for _, bad := range invalid {
			raw[key] = []byte(bad)
			_, err := input.Decode(raw)
			var ve *resource.ValidationError
			if !errors.As(err, &ve) || ve.Fields[key] == "" {
				t.Fatalf("%s = %s accepted: %v", key, bad, err)
			}
		}
		raw[key] = old
	}
}

func TestCollectionChoiceBeforeRun(t *testing.T) {
	ran := false
	spec := CollectionAction{Key: "sync", Label: "Sync", Fields: []resource.Field{
		fields.MultiSelect("tags", "Tags", []resource.Choice{{Value: "a", Label: "A"}}, fields.CollectionAsSlice(), fields.Required()),
	}, Run: func(context.Context, map[string]any) (resource.ActionEffect, error) {
		ran = true
		return resource.ActionEffect{}, nil
	}}
	actions, err := compileCollectionActions([]CollectionAction{spec})
	if err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context) error { return nil }
	ctx := t.Context()
	info, err := authorizedCollectionActionsFor(ctx, actions, allow)
	if err != nil || len(info) != 1 || len(info[0].Form.Choices["tags"]) != 1 {
		t.Fatalf("form = %+v, %v", info, err)
	}
	for _, value := range []string{`[]`, `["gone"]`, `["a","a"]`, `["a"]`} {
		_, err = executeCollectionActionFor(ctx, actions, allow, "sync", map[string]json.RawMessage{"tags": []byte(value)}, true)
		valid := value == `["a"]`
		if (err == nil) != valid || ran != valid {
			t.Fatalf("%s: ran=%v, err=%v", value, ran, err)
		}
	}
}

func TestPasswordActionInput(t *testing.T) {
	type input struct{ Secret string }
	compile := func(options ...fields.Option) (*actionInputForm, error) {
		controls := []resource.Field{fields.Password("secret", "Secret", options...)}
		in, _, err := compileActionInput(reflect.TypeFor[input](), true, controls, nil, nil)
		return in, err
	}
	if _, err := compile(fields.Initial("old")); err == nil {
		t.Fatal("accepted a password default")
	}
	in, err := compile(fields.Required())
	if err != nil {
		t.Fatal(err)
	}
	if form := in.actionForm(nil, nil); form.Fields[0].Read || len(form.InitialValues) != 0 {
		t.Fatal("readable secret")
	}
	if _, err := in.decodeActionPayload(nil, nil); err == nil {
		t.Fatal("missing password accepted")
	}
	got, err := in.decodeActionPayload(nil, map[string]json.RawMessage{"secret": []byte(`"new"`)})
	if err != nil || got["secret"] != "new" {
		t.Fatalf("new input = %v, %v", got, err)
	}
	if actionControl(in.fields[0].field) {
		t.Fatal("allowed password as action output")
	}
}

func TestActionLoaderChecksCurrentKeys(t *testing.T) {
	type key string
	current := []resource.Choice{{Value: "a", Label: "A"}}
	action := boundAction[specRecord]{choiceLoaders: map[string]func(context.Context, string) ([]resource.Choice, error){
		"channel": func(context.Context, string) ([]resource.Choice, error) { return current, nil },
	}}
	store := actionSpecStore(t)
	raw := map[string]json.RawMessage{"channel": []byte(`"a"`)}
	if err := store.validateActionChoices(t.Context(), &action, nil, raw); err != nil {
		t.Fatal(err)
	}
	current = nil
	for _, goInput := range []bool{false, true} {
		var values map[string]any
		if goInput {
			values = map[string]any{"channel": key("a")}
			raw = nil
		}
		err := store.validateActionChoices(t.Context(), &action, values, raw)
		var ve *resource.ValidationError
		if !errors.As(err, &ve) || ve.Fields["channel"] == "" {
			t.Fatalf("retired key accepted: %v", err)
		}
	}
}

func TestPasswordCRUDProjection(t *testing.T) {
	type row struct{ Secret string }
	b := binding{field: fields.Password("secret", "Secret", fields.Required()), typ: reflect.TypeFor[string](), index: []int{0}}
	b.field.Column = "secret"
	bindings := []binding{b}
	old := row{Secret: "preserved"}
	projected := visibleScalarValues(bindings, reflect.ValueOf(old), resolvedFieldPolicy{})
	if _, visible := projected["secret"]; visible || b.readablePrimitive() {
		t.Fatal("password available in form values or history")
	}
	for _, raw := range []string{`""`, `null`, `"new"`} {
		values, err := validateValues(bindings, resource.Update, map[string]json.RawMessage{"secret": []byte(raw)}, binding.decode)
		if err != nil {
			t.Fatal(err)
		}
		if raw == `"new"` && values["secret"] != "new" || raw != `"new"` && len(values) != 0 {
			t.Fatalf("unexpected password update: %v", values)
		}
	}
	b.field.Initial = &resource.InitialValue{Value: "old"}
	if _, err := compileInitialValues([]binding{b}, nil); err == nil {
		t.Fatal("password default reached create values")
	}
}
