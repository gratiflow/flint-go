package laravelmodel //nolint:testpackage // Check registration and decoding on the private action compiler.

import (
	"context"
	"errors"
	"testing"

	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestActionFieldReuse(t *testing.T) {
	t.Parallel()

	notes := fields.Text("notes", "Message", fields.Column("message"), fields.Editable(), fields.Filterable(),
		fields.Initial("private"), fields.Required(), fields.MaxLength(8, fields.SoftLimit))
	status := fields.Select("status", "Status", []resource.Choice{{Value: "new", Label: "New"}}, fields.Filterable())
	s, err := compileModel(resource.Definition[specRecord]{
		Key: "records", Title: "Records", Concurrency: resource.Concurrency{RevisionColumn: "revision"},
		Fields: []resource.Field{notes, status},
	}, Options[specRecord]{})
	if err != nil {
		t.Fatal(err)
	}
	type input struct{ Notes, Status string }
	spec := FormAction[specRecord, input]("note", "Note").Authorize(specPolicy).Writes("notes").
		Fields(fields.ForAction(notes, fields.MaxLength(2, fields.StrictLimit)), fields.ForAction(status, fields.Required())).
		Handle(func(_ context.Context, _ specRecord, in input) (map[string]any, error) {
			return map[string]any{"notes": in.Notes}, nil
		})
	action, err := spec.bindAction(s)
	if err != nil {
		t.Fatal(err)
	}
	form := action.info.Form
	if form.InitialValues["notes"] == "private" || !form.Fields[0].StrictLimit || form.Fields[0].MaxLength != 2 ||
		form.Fields[0].Filter || len(form.Choices["status"]) != 1 || form.Choices["status"][0].Value != "new" {
		t.Fatalf("unexpected action form: %+v", form)
	}
	for _, invalid := range []struct {
		key    string
		values map[string]any
	}{
		{"notes", map[string]any{"status": "new"}},
		{"notes", map[string]any{"notes": "я🌱!", "status": "new"}},
		{"status", map[string]any{"notes": "ok"}},
		{"status", map[string]any{"notes": "ok", "status": "other"}},
	} {
		_, err := action.prepare(invalid.values, nil)
		if problem, ok := errors.AsType[*resource.ValidationError](err); !ok || problem.Fields[invalid.key] == "" {
			t.Errorf("expected %q error for %v, got %v", invalid.key, invalid.values, err)
		}
	}
	run, err := action.prepare(map[string]any{"notes": "я🌱", "status": "new"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	patch, err := run(t.Context(), specRecord{Message: "saved"})
	if err != nil || patch["notes"] != "я🌱" {
		t.Fatalf("unexpected action patch: %v, %v", patch, err)
	}
	if s.fields[0].field.MaxLength != 8 || s.fields[1].field.Required {
		t.Fatal("local overrides changed the compiled resource")
	}
	widened := fields.ForAction(status, func(f *resource.Field) {
		f.Options = append(f.Options, resource.Choice{Value: "other", Label: "Other"})
	})
	if _, err := spec.Fields(fields.ForAction(notes), widened).bindAction(s); err == nil {
		t.Fatal("a local override widened the resource choices")
	}
	if _, err := spec.AllowBulk().bindAction(s); err == nil {
		t.Fatal("single-record source was allowed on a bulk action")
	}
}

func TestActionFieldReuseInvalidSource(t *testing.T) {
	t.Parallel()

	type input struct{ Notes string }
	attachment := fields.File("attachment", "Attachment", resource.Upload{MaxBytes: 16, MediaTypes: []string{"text/plain"}},
		fields.Column("deleted_at"))
	s := actionSpecStore(t, attachment)
	spec := FormAction[specRecord, input]("note", "Note").Authorize(specPolicy).Writes("notes").
		Handle(func(_ context.Context, _ specRecord, in input) (map[string]any, error) {
			return map[string]any{"notes": in.Notes}, nil
		})
	for name, control := range map[string]resource.Field{
		"empty source":   fields.ForAction(fields.Text("", "Notes"), func(f *resource.Field) { f.Key = "notes" }),
		"unknown source": fields.ForAction(fields.Text("unknown", "Notes"), func(f *resource.Field) { f.Key = "notes" }),
		"file as text":   fields.ForAction(attachment, func(f *resource.Field) { f.Key = "notes" }),
		"wrong kind":     fields.ForAction(fields.Textarea("notes", "Notes")),
		"local slug":     fields.ForAction(fields.Text("notes", "Notes"), fields.SlugFrom("status")),
	} {
		if _, err := spec.Fields(control).bindAction(s); err == nil {
			t.Errorf("registered action with %s", name)
		}
	}
	if _, err := spec.Fields(fields.Textarea("notes", "Notes")).bindAction(s); err != nil {
		t.Fatalf("standalone input sharing a resource key must remain independent: %v", err)
	}
}

func TestActionSourceEditors(t *testing.T) {
	t.Parallel()

	repeater := func(child resource.Field) resource.Field {
		return fields.JSONRepeater[struct{ Type string }]("items", "Items", []resource.Field{child})
	}
	for _, invalid := range []resource.Field{
		fields.FileFromProfile("attachment", "Attachment", "private"),
		fields.Password("password", "Password"),
		fields.Rating("rating", "Rating", fields.RateOnce()),
		fields.Slug("slug", "Slug", fields.SlugFrom("name")),
		fields.MoneyMinor("price", "Price", fields.Currency("EUR")),
		fields.Text("name", "Name", fields.Translatable()),
		fields.DynamicSelect("owner", "Owner", fields.SearchChoicesBy("email")),
		repeater(fields.Password("secret", "Secret")),
		repeater(fields.DynamicSelect("type", "Type")),
	} {
		if err := validateActionSource(invalid); err == nil {
			t.Errorf("accepted incompatible source %q (%s)", invalid.Key, invalid.Kind)
		}
	}
	for _, valid := range []resource.Field{
		fields.Integer("price", "Price", fields.Currency("EUR")),
		fields.DynamicSelect("owner", "Owner"),
		repeater(fields.Select("type", "Type", []resource.Choice{{Value: "a", Label: "A"}})),
	} {
		if err := validateActionSource(valid); err != nil {
			t.Errorf("rejected compatible source %q: %v", valid.Key, err)
		}
	}
}

func TestActionRepeaterShape(t *testing.T) {
	t.Parallel()
	item := func(child resource.Field) resource.Field {
		return fields.JSONRepeater[struct{ Kind string }]("items", "Items", []resource.Field{child})
	}
	selectItem := func(value string) resource.Field {
		return item(fields.Select("kind", "Kind", []resource.Choice{{Value: value, Label: "Active"}}))
	}
	field := selectItem("one")
	if !compatibleActionRepeater(field.JSONRepeater, fields.ForAction(field).JSONRepeater) {
		t.Fatal("compatible copy rejected")
	}
	for _, other := range []resource.Field{item(fields.Text("kind", "Kind")), selectItem("two")} {
		if compatibleActionRepeater(field.JSONRepeater, other.JSONRepeater) {
			t.Fatal("accepted a different input schema")
		}
	}
	type nested struct{ Items string }
	action := boundAction[specRecord]{info: resource.RecordActionInfo{Form: &resource.ActionForm{}}}
	input := &actionInputForm{fields: []binding{{field: item(fields.Password("secret", "Password"))}}}
	resolver := &ActionFormResolver[specRecord, nested]{Dependencies: []string{"items"}}
	if err := bindActionForm(&action, actionSpecStore(t), input, resolver); err == nil {
		t.Fatal("accepted a secret dependency")
	}
}
