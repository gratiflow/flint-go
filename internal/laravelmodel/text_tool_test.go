package laravelmodel_test

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestTextToolDeclarations(t *testing.T) {
	t.Parallel()
	compile := func(f resource.Field) error {
		def := sectionDefinition()
		def.Presentation = resource.Presentation{}
		def.Fields = []resource.Field{f}
		_, err := laravelmodel.Compile(def, sectionOptions())
		return err
	}
	for _, id := range []string{"", "a", "helper-2", strings.Repeat("x", 64)} {
		if err := compile(fields.Textarea("notes", "Notes", fields.Editable(), fields.TextTool(id))); err != nil {
			t.Errorf("valid ID %q: %v", id, err)
		}
	}
	for _, id := range []string{" ", " x", "X", "9", "_", "a.b", "a/b", "https://example.com", strings.Repeat("x", 65)} {
		if err := compile(fields.Text("notes", "Notes", fields.Editable(), fields.TextTool(id))); err == nil ||
			!strings.Contains(err.Error(), "notes") || !strings.Contains(err.Error(), "TextTool") {
			t.Errorf("invalid ID %q: %v", id, err)
		}
	}
	tool := fields.TextTool("dictation")
	for _, f := range []resource.Field{
		fields.Password("notes", "Notes", tool),
		fields.File("notes", "Notes", resource.Upload{MaxBytes: 64, MediaTypes: []string{"text/plain"}}, tool),
		fields.Slug("notes", "Notes", fields.SlugFrom("shipping"), tool),
		fields.Boolean("delivery", "Delivery", tool),
		fields.Integer("id", "ID", tool),
		fields.Select("notes", "Notes", []resource.Choice{{Value: "a", Label: "A"}}, tool),
		fields.HTML("notes", "Notes", tool),
		fields.RichText("notes", "Notes", tool),
		fields.Text("notes", "Notes", tool, fields.Component("custom")),
		fields.Textarea("notes", "Notes", fields.Component("custom"), tool),
	} {
		if err := compile(f); err == nil || !strings.Contains(err.Error(), f.Key) {
			t.Errorf("incompatible %s field %q: %v", f.Kind, f.Key, err)
		}
	}
}

func TestTextToolActionScope(t *testing.T) {
	t.Parallel()
	type input struct{ Comment string }
	tool := fields.TextTool("dictation")
	comment := fields.Textarea("comment", "Comment", tool)
	action := laravelmodel.FormAction[sectionOrder, input]("note", "Note").
		Authorize(func(context.Context, sectionOrder) error { return nil }).
		Fields(comment).Writes("notes").
		Handle(func(_ context.Context, _ sectionOrder, in input) (map[string]any, error) {
			return map[string]any{"notes": in.Comment}, nil
		})
	opts := sectionOptions()
	for _, invalid := range []laravelmodel.RecordAction[sectionOrder]{
		action.AllowBulk(),
		action.ChoiceLoader("comment", func(context.Context, string) ([]resource.Choice, error) {
			return nil, nil
		}),
		action.ResolveForm(laravelmodel.ActionFormResolver[sectionOrder, input]{
			ChoiceFields: []string{"comment"},
			Resolve: func(context.Context, laravelmodel.ActionFormInput[sectionOrder, input]) (laravelmodel.ActionFormState, error) {
				return laravelmodel.ActionFormState{}, nil
			},
		}),
		action.Fields(fields.Text("comment", "Comment", tool, fields.Tree("parent_id"))),
		action.Fields(fields.Text("comment", "Comment", tool, fields.Stars(5))),
		action.Fields(fields.Text("comment", "Comment", tool, func(f *resource.Field) {
			f.Gallery = &resource.GalleryUpload{}
		})),
		action.Fields(fields.Text("comment", "Comment", tool, fields.Component("custom"))),
		action.Fields(fields.Slug("comment", "Comment", tool)),
		action.Fields(fields.JSONRepeater[input]("items", "Items", []resource.Field{comment})),
	} {
		opts.Actions = []laravelmodel.RecordAction[sectionOrder]{invalid}
		if _, err := laravelmodel.Compile(sectionDefinition(), opts); err == nil ||
			!strings.Contains(err.Error(), "comment") || !strings.Contains(err.Error(), "TextTool") {
			t.Errorf("invalid action input: %v", err)
		}
	}
	for _, collection := range []bool{false, true} {
		if _, err := laravelmodel.CompileMapActionFields([]resource.Field{comment}, collection); err == nil {
			t.Errorf("accepted text tool on map action (collection=%t)", collection)
		}
	}
}

func TestTextToolRejectsStringRelation(t *testing.T) {
	t.Parallel()
	compile := func(tool string) error {
		_, err := laravelmodel.Compile(resource.Definition[initialMember]{
			Key: "members", Title: "Members", Concurrency: resource.Concurrency{LastWriteWins: true},
		}, laravelmodel.Options[initialMember]{
			Scope:     func(_ context.Context, q *model.Builder[initialMember]) *model.Builder[initialMember] { return q },
			Authorize: func(context.Context, resource.Operation, *initialMember) error { return nil },
			Relations: []laravelmodel.Relation[initialMember]{
				laravelmodel.BelongsTo[initialMember]("team", "Team", "team",
					func(_ context.Context, q *model.Builder[initialTeam]) *model.Builder[initialTeam] { return q },
					func(team initialTeam) string { return team.ID }, fields.Editable(), fields.TextTool(tool)),
			},
		})
		return err
	}
	if err := compile(""); err != nil {
		t.Fatal(err)
	}
	if err := compile("dictation"); err == nil ||
		!strings.Contains(err.Error(), "team") || !strings.Contains(err.Error(), "TextTool") {
		t.Fatalf("string relationship accepted a text tool: %v", err)
	}
}

func TestTextToolPreservesSectionsHistoryAndExport(t *testing.T) {
	t.Parallel()
	ctx := sectionContext(t)
	sectionData(t, ctx)
	ctx, journal := journalFixture(t, ctx)
	compile := func(tool string) laravelmodel.Compiled {
		t.Helper()
		def, opts := sectionDefinition(), sectionOptions()
		def.Fields[1] = fields.Textarea("billing", "Billing", fields.Editable(), fields.TextTool(tool))
		opts.Export = laravelmodel.Export[sectionOrder]().Fields("billing").Formats(excel.CSV).
			Authorize(func(context.Context) error { return nil })
		opts.History = laravelmodel.History[sectionOrder]().Fields("billing").
			AuthorizeView(func(context.Context, sectionOrder) error { return nil })
		c, err := laravelmodel.Compile(def, opts)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	plain, marked := compile(""), compile("dictation")
	state := func(c laravelmodel.Compiled) *laravelmodel.SectionState {
		t.Helper()
		_, s, err := asCap[laravelmodel.SectionEditable](t, c).EditSections(ctx, "1")
		if err != nil || s == nil || s.Sections["bill"].Values["billing"] != "b" {
			t.Fatalf("billing section: %+v, %v", s, err)
		}
		return s
	}
	before := state(plain)
	if !reflect.DeepEqual(before, state(marked)) {
		t.Fatal("text tool changed an independent section or its snapshot")
	}
	patch := sectionInput(before.Sections["bill"], "billing", "Москва")
	if _, err := asCap[laravelmodel.SectionEditable](t, marked).SaveSection(ctx, "1", "bill", patch); err != nil {
		t.Fatal(err)
	}
	change := historyEvents(t, ctx, journal, 1)[0]
	if change.Before["billing"] != "b" || change.After["billing"] != "Москва" {
		t.Fatalf("billing history: %+v", change)
	}
	export := func(c laravelmodel.Compiled) string {
		t.Helper()
		var buf bytes.Buffer
		exp := asCap[laravelmodel.Exportable](t, c)
		if _, err := exp.Export(ctx, resource.Query{}, laravelmodel.ExportSelection{}, excel.CSV, "", &buf, 10); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if csv := export(marked); csv != export(plain) || !strings.Contains(csv, "Москва") {
		t.Fatalf("billing CSV: %q", csv)
	}
}
