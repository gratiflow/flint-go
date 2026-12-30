package fields

import (
	"maps"
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

// ForAction copies a resource field's input settings into a form action.
// Options apply to the copy only. Model columns, initial values, live validation
// rules and CRUD permissions stay with the resource. The action must supply
// its own dynamic choices and authorize its own writes.
func ForAction(source resource.Field, options ...Option) resource.Field {
	if source.Key == "" {
		// A local key override must not turn a missing source into a standalone input.
		return resource.Field{}
	}
	f := actionInput(source)
	if source.KeyValue != nil {
		cfg := *source.KeyValue
		f.KeyValue = &cfg
	}
	if source.Tags != nil {
		cfg := *source.Tags
		cfg.Suggestions = slices.Clone(cfg.Suggestions)
		f.Tags = &cfg
	}
	if source.JSONRepeater != nil {
		cfg := *source.JSONRepeater
		cfg.Fields = make([]resource.Field, len(source.JSONRepeater.Fields))
		for i, child := range source.JSONRepeater.Fields {
			cfg.Fields[i] = actionInput(child)
		}
		cfg.Choices = maps.Clone(cfg.Choices)
		for key, choices := range cfg.Choices {
			cfg.Choices[key] = slices.Clone(choices)
		}
		f.JSONRepeater = &cfg
	}
	for _, option := range options {
		if option != nil {
			option(&f)
		}
	}
	// Tags and JSONRepeater read limits from their editor configs.
	if f.Tags != nil && f.MaxItems != source.MaxItems {
		f.Tags.MaxItems = f.MaxItems
	}
	if cfg := f.JSONRepeater; cfg != nil {
		if f.MinItems != source.MinItems {
			cfg.MinItems = f.MinItems
		}
		if f.MaxItems != source.MaxItems {
			cfg.MaxItems = f.MaxItems
		}
	}
	// Applying another set of options to a renamed action field must still
	// check the original resource field.
	f.ActionSource = source.ActionSource
	if f.ActionSource == "" {
		f.ActionSource = source.Key
	}
	return f
}

// Keep this list explicit so new resource metadata stays private by default.
func actionInput(f resource.Field) resource.Field {
	return resource.Field{
		Key: f.Key, Kind: f.Kind, Read: f.Read, Label: f.Label, Labels: maps.Clone(f.Labels),
		Component: f.Component, Placeholder: f.Placeholder, Tooltip: f.Tooltip, ColSpan: f.ColSpan,
		Required: f.Required, Nullable: f.Nullable, Format: f.Format, ScaleDecimals: f.ScaleDecimals,
		MaxLength: f.MaxLength, StrictLimit: f.StrictLimit, Counter: f.Counter,
		Options: slices.Clone(f.Options), ChoiceMode: f.ChoiceMode,
		MinItems: f.MinItems, MaxItems: f.MaxItems,
		MaxJSONBytes: f.MaxJSONBytes, MaxJSONDepth: f.MaxJSONDepth,
	}
}
