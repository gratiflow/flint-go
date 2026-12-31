//nolint:testpackage // Check private field expansion without exporting compiler internals.
package laravelmodel

import (
	"testing"

	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestTranslationBindings(t *testing.T) {
	spec := &resource.TranslationColumns{
		Locales: []string{"ru", "en"},
		Column:  func(key, locale string) string { return key + "_" + locale },
	}
	for _, tt := range []struct {
		name     string
		mode     fields.Option
		fallback string
		required bool
	}{
		{"fallback", fields.FallbackLocale("ru"), "title", false},
		{"missing", fields.ShowMissing(), "", false},
		{"required", fields.RequiredLocales("ru", "en"), "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			def := resource.Definition[struct{}]{Fields: []resource.Field{
				fields.Text("title", "Title", fields.Editable(), fields.MaxLength(3, fields.SoftLimit),
					fields.TextTool("dictation"), fields.Translatable(), tt.mode),
				fields.Integer("price", "Price", fields.Editable()),
			}}
			unchanged, err := translationFields(def.Fields, def.Presentation.Rules, nil)
			if err != nil || len(unchanged) != 2 {
				t.Fatal("disabled translations changed the resource")
			}
			got, err := translationFields(def.Fields, def.Presentation.Rules, spec)
			if err != nil || len(got) != 3 {
				t.Fatalf("fields: %v, %v", got, err)
			}
			en := got[1]
			if en.Key != "title_en" || en.Column != "title_en" || en.Required != tt.required ||
				en.TranslationInput.Source != "title" || en.TranslationInput.SourceLocale != "ru" ||
				en.TranslationInput.Fallback != tt.fallback || en.TextTool != "dictation" || got[0].TextTool != en.TextTool ||
				en.MaxLength != 3 || en.Initial != nil || !en.HideOnIndex || !en.HideOnDetail || got[2].Key != "price" {
				t.Fatalf("wrong binding: %#v", en)
			}
			if got[0].Required != tt.required || def.Fields[0].Required {
				t.Fatal("shared definition was mutated")
			}
		})
	}
}

func TestTranslationConfigurationFailsClosed(t *testing.T) {
	t.Parallel()
	def := resource.Definition[struct{}]{Fields: []resource.Field{fields.Text("name", "Name", fields.FallbackLocale("fr"))}}
	for _, locales := range [][]string{{"en", "ru"}, {"en", "en"}, {"en", "../fr"}, {"ru"}} {
		cfg := &resource.TranslationColumns{Locales: locales, Column: func(string, string) string { return "name_en" }}
		if _, err := translationFields(def.Fields, def.Presentation.Rules, cfg); err == nil {
			t.Errorf("accepted %q", locales)
		}
	}
}
