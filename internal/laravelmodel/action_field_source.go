package laravelmodel

import (
	"fmt"
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

// Inspect the registered field before accepting its input-only copy. A file
// upload, for example, has kind text but must never become a plain text input.
func validateActionSource(source resource.Field) error {
	if source.Key == "" || source.ActionSource != "" || !source.Read || source.Kind == resource.Password ||
		source.ActionFile != nil || unsupportedActionEditor(source) {
		return fmt.Errorf("unsupported action source field %q", source.Key)
	}
	return nil
}

func unsupportedActionEditor(f resource.Field) bool {
	switch {
	case f.Slug != nil, f.Rating != nil, f.MoneyInput, f.Translation != nil, f.TranslationInput != nil:
		return true
	case f.Upload != nil, f.UploadProfile != nil, f.ConfigureUpload != nil, f.Gallery != nil:
		return true
	case f.RelationMany, len(f.PivotFields) != 0, f.QuickCreate != nil,
		f.Tree != nil, len(f.MorphTargets) != 0, f.ChoiceSearchColumn != "":
		return true
	case f.RichTextUpload != nil, f.RichTextImages != nil, f.RichTextMedia != nil, f.RichTextPreset != "":
		return true
	case f.Code != nil, f.JSONObject != nil:
		return true
	case f.JSONRepeater != nil:
		return f.Kind != resource.JSONRepeater || !supportedActionRepeater(f.JSONRepeater)
	default:
		return false
	}
}

// Both clients render only scalar editors inside a JSON repeater.
func supportedActionRepeater(cfg *resource.JSONRepeaterConfig) bool {
	selects := 0
	for _, child := range cfg.Fields {
		if !child.Read || child.Component != "" || child.ActionSource != "" || child.JSONRepeater != nil ||
			child.ActionFile != nil || unsupportedActionEditor(child) {
			return false
		}
		switch child.Kind {
		case resource.Text, resource.Textarea, resource.Boolean, resource.Integer,
			resource.Float, resource.Decimal, resource.Date, resource.Color:
		case resource.Select:
			selects++
			if len(child.Options) == 0 || !slices.Equal(cfg.Choices[child.Key], child.Options) {
				return false
			}
		default:
			return false
		}
	}
	return len(cfg.Choices) == selects
}

// A local override may narrow the values of a nested select. Switching
// editor kinds or inventing a child would change the resource's input schema.
func compatibleActionRepeater(source, target *resource.JSONRepeaterConfig) bool {
	if source == nil || target == nil || len(source.Fields) != len(target.Fields) {
		return false
	}
	for _, child := range target.Fields {
		i := slices.IndexFunc(source.Fields, func(f resource.Field) bool { return f.Key == child.Key })
		if i < 0 || source.Fields[i].Kind != child.Kind {
			return false
		}
		for _, opt := range child.Options {
			if !slices.ContainsFunc(source.Fields[i].Options, func(c resource.Choice) bool { return c.Value == opt.Value }) {
				return false
			}
		}
	}
	return true
}
