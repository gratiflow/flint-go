package fields_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"go.laravel.com/validation/rule"

	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

func TestForActionCopiesOnlyInputSettings(t *testing.T) {
	t.Parallel()

	source := fields.Text("internal_name", "Name", fields.Column("full_name"), fields.Editable(),
		fields.Initial("create-only"), fields.Precognition(rule.Max(10)), fields.TextTool("dictation"),
		fields.Searchable(), fields.Filterable(), fields.Sortable(), fields.HideOnDetail(),
		fields.DisplayComponent("display-name"), fields.IndexComponent("index-name"),
		fields.Labels(map[string]string{"ru": "Имя"}),
		fields.Placeholder("Type here"), fields.Tooltip("Help"), fields.ColSpan(2),
		fields.Required(), fields.MaxLength(10, fields.StrictLimit), fields.Counter())
	input := fields.ForAction(source, nil, fields.Placeholder("Confirm"), func(f *resource.Field) {
		f.Key = "name"
		f.ActionSource = "other"
		f.Labels["ru"] = "Новое имя"
	})
	want := resource.Field{
		Key: "name", ActionSource: "internal_name", Label: "Name", Labels: map[string]string{"ru": "Новое имя"},
		Kind: resource.Text, Read: true, Placeholder: "Confirm", Tooltip: "Help", ColSpan: 2,
		Required: true, MaxLength: 10, StrictLimit: true, Counter: true,
	}
	if !reflect.DeepEqual(input, want) {
		t.Fatalf("unexpected action input: %+v", input)
	}
	if fields.ForAction(source, fields.TextTool("translate")).TextTool != "translate" || source.TextTool != "dictation" {
		t.Fatal("action text tools must be independent of the resource")
	}
	if fields.ForAction(input, fields.Required()).ActionSource != source.Key {
		t.Fatal("a second override changed the source used for permission checks")
	}
	if source.Labels["ru"] != "Имя" || source.Placeholder != "Type here" || !source.Precognitive || len(source.LiveRules) != 1 {
		t.Fatal("local overrides changed the resource")
	}
	data, err := json.Marshal(input)
	if err != nil || bytes.Contains(data, []byte("internal_name")) || bytes.Contains(data, []byte("textTool")) {
		t.Fatalf("action source must stay server-side: %s (%v)", data, err)
	}
}

func TestForActionKeepsCompatibleEditor(t *testing.T) {
	t.Parallel()

	source := fields.ScaledInt("amount", "Amount", 2, fields.Component("money"), fields.Required())
	input := fields.ForAction(source)
	if input.Component != "money" || input.ScaleDecimals != 2 || !input.Required {
		t.Fatal("configured editor or validation was lost")
	}
	if fields.ForAction(source, fields.Component("other")).Component != "other" || source.Component != "money" {
		t.Fatal("editor override affected the resource")
	}
}

func TestForActionDoesNotShareMutableSettings(t *testing.T) {
	t.Parallel()

	choices := []resource.Choice{{Value: "a", Label: "A"}}
	multi := fields.MultiSelect("values", "Values", choices, fields.LocalChoices(), fields.MinItems(1), fields.MaxItems(3))
	input := fields.ForAction(multi, fields.MaxItems(2), fields.ListChoices())
	input.Options[0].Label = "Changed"
	if multi.Options[0].Label != "A" || multi.MaxItems != 3 || input.MaxItems != 2 ||
		input.MinItems != 1 || input.ChoiceMode != "list" {
		t.Fatal("multiselect choices or limits were lost or shared")
	}

	tags := fields.Tags("tags", "Tags", fields.TagSuggestions("a"), fields.MaxItems(4), fields.MaxTagLength(8))
	input = fields.ForAction(tags, fields.MaxItems(2))
	input.Tags.Suggestions[0] = "b"
	if tags.Tags.Suggestions[0] != "a" || tags.Tags.MaxItems != 4 || input.Tags.MaxItems != 2 || input.Tags.MaxTagLength != 8 {
		t.Fatal("tag suggestions or limits were lost or shared")
	}

	attrs := fields.KeyValue("attrs", "Attributes", fields.MaxPairs(5), fields.KeyValueLabels("Key", "Value"))
	input = fields.ForAction(attrs, fields.MaxPairs(2))
	if input.KeyValue.KeyLabel != "Key" || input.KeyValue.MaxPairs != 2 || attrs.KeyValue.MaxPairs != 5 {
		t.Fatal("key-value options changed the original field")
	}
}

func TestForActionIsolatesRepeaterSettings(t *testing.T) {
	t.Parallel()

	child := fields.Select("type", "Type", []resource.Choice{{Value: "a", Label: "A"}},
		fields.Labels(map[string]string{"ru": "Тип"}), fields.Initial("a"))
	source := fields.JSONRepeater[struct{ Type string }]("items", "Items", []resource.Field{child},
		fields.MinItems(1), fields.MaxItems(4), fields.RepeaterAddLabel("More"))
	input := fields.ForAction(source, fields.MinItems(0), fields.MaxItems(2), fields.RepeaterReorderable())
	cfg := input.JSONRepeater
	if cfg.MinItems != 0 || cfg.MaxItems != 2 || !cfg.Reorderable || cfg.AddLabel != "More" || cfg.Fields[0].Initial != nil {
		t.Fatalf("unexpected repeater config: %+v", cfg)
	}
	cfg.Fields[0].Labels["ru"] = "Другое"
	cfg.Fields[0].Options[0].Value = "b"
	cfg.Choices["type"][0].Value = "c"
	orig := source.JSONRepeater
	if orig.Reorderable || orig.MinItems != 1 || orig.MaxItems != 4 || orig.Fields[0].Labels["ru"] != "Тип" ||
		orig.Fields[0].Options[0].Value != "a" || orig.Choices["type"][0].Value != "a" {
		t.Fatal("action edits changed nested resource fields")
	}
}
