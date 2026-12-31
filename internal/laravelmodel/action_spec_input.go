package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/resource"
)

func copyActionRules(rules map[string]resource.FieldRules) map[string]resource.FieldRules {
	if len(rules) == 0 {
		return nil
	}
	return clonePresentation(&resource.Presentation{Rules: rules}).Rules
}

type actionInputForm struct {
	fields        []binding
	descriptor    resource.Descriptor
	initialValues map[string]any
}

// The form has no table, ID or write policy. Use the resource field compiler,
// decoder and conditional rules against the input struct alone.
func compileActionInput(
	typ reflect.Type,
	withForm bool,
	fields []resource.Field,
	rules map[string]resource.FieldRules,
	choiceLoaders map[string]func(context.Context, string) ([]resource.Choice, error),
	resolved ...string,
) (*actionInputForm, []string, error) {
	if !withForm {
		if len(fields) != 0 || len(rules) != 0 || len(choiceLoaders) != 0 {
			return nil, nil, errors.New("action inputs require FormAction")
		}
		return &actionInputForm{}, nil, nil
	}
	if len(fields) == 0 {
		return nil, nil, errors.New("form action requires fields")
	}
	columns, err := mappedColumns(typ)
	if err != nil {
		return nil, nil, err
	}
	controls := slices.Clone(fields)
	dynamicKeys, err := prepareActionControls(controls, choiceLoaders, resolved...)
	if err != nil {
		return nil, nil, err
	}
	bindings, err := compileFields(typ, controls, columns, binding{}, binding{}, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range bindings {
		if len(f.index) != 1 || f.customInitialDecoder() {
			return nil, nil, fmt.Errorf("action input %q requires a directly mapped form value", f.field.Key)
		}
	}
	initial, err := compileInitialValues(bindings, nil)
	if err != nil {
		return nil, nil, err
	}
	d := resource.Descriptor{Presentation: clonePresentation(&resource.Presentation{Rules: rules})}
	if err := validateFormFeatures(d, bindings); err != nil {
		return nil, nil, err
	}
	return &actionInputForm{fields: bindings, descriptor: d, initialValues: initial}, dynamicKeys, nil
}

func prepareActionControls(
	controls []resource.Field,
	choiceLoaders map[string]func(context.Context, string) ([]resource.Choice, error),
	resolved ...string,
) ([]string, error) {
	var dynamicKeys []string
	for i, f := range controls {
		loader := choiceLoaders[f.Key]
		hasChoices := loader != nil || slices.Contains(resolved, f.Key)
		if f.TextTool != "" && hasChoices {
			return nil, fmt.Errorf("action input %q: TextTool cannot be combined with a choice source", f.Key)
		}
		control := f
		// Form inputs can use a registered editor. Keep the restrictions on
		// model writes and map-based commands independent of this form.
		control.Component = ""
		if !actionControlFor(control, hasChoices) ||
			f.ChoiceSearchColumn != "" || f.Filter || f.Searchable || f.Sortable ||
			f.ToggleFilter.Key != "" || len(f.Badges) != 0 || f.ListText != nil || f.Currency != "" {
			return nil, fmt.Errorf("unsupported action input %q", f.Key)
		}
		if f.Kind == resource.ActionFile && f.ActionFile != nil && len(f.ActionFile.MediaTypes) > 0 {
			if err := validateUploadMedia(f.ActionFile.MediaTypes, ""); err != nil {
				return nil, fmt.Errorf("action input %q: %w", f.Key, err)
			}
		}
		if loader != nil {
			dynamicKeys = append(dynamicKeys, f.Key)
		}
		controls[i].Create = true
		controls[i].Update = false
	}
	for key, loader := range choiceLoaders {
		if loader == nil || !slices.Contains(dynamicKeys, key) {
			return nil, fmt.Errorf("invalid choice loader for %q", key)
		}
	}
	return dynamicKeys, nil
}

func actionControl(f resource.Field) bool {
	return f.Kind != resource.Password && actionControlFor(f, false)
}

func actionControlFor(f resource.Field, hasChoiceLoader bool) bool {
	if f.Read == (f.Kind == resource.Password) || f.Component != "" || f.Upload != nil ||
		f.UploadProfile != nil || f.ConfigureUpload != nil || f.Display != "" {
		return false
	}
	switch f.Kind {
	case resource.Password, resource.Text, resource.Textarea, resource.Boolean, resource.Integer,
		resource.Date, resource.DateTime, resource.Decimal, resource.Float,
		resource.Color, resource.Tags, resource.KeyValue, resource.JSONRepeater,
		resource.ActionFile:
		return true
	case resource.Select:
		return len(f.Options) > 0 || hasChoiceLoader
	case resource.MultiSelect:
		return len(f.Options) > 0
	default:
		return false
	}
}

func (f *actionInputForm) checkActionLabels(labels map[string]map[string]map[string]string) error {
	for field, options := range labels {
		i := slices.IndexFunc(f.fields, func(b binding) bool { return b.field.Key == field })
		if i < 0 || len(f.fields[i].choices) == 0 {
			return fmt.Errorf("unknown action select field %q", field)
		}
		for key := range options {
			if _, ok := f.fields[i].choices[key]; !ok {
				return fmt.Errorf("unknown action choice %q on %q", key, field)
			}
		}
	}
	return nil
}

func (f *actionInputForm) actionForm(labels map[string]map[string]map[string]string, dynamicKeys []string) *resource.ActionForm {
	form := &resource.ActionForm{
		InitialValues: createValuesForFields(f.fields, f.initialValues, nil, resolvedFieldPolicy{}),
		Fields:        make([]resource.Field, len(f.fields)),
		ChoiceSearch:  slices.Clone(dynamicKeys),
	}
	if hasPresentationRules(f.descriptor.Presentation) {
		form.Rules = copyActionRules(f.descriptor.Presentation.Rules)
	}
	for i, b := range f.fields {
		field := b.field
		if len(field.Options) > 0 {
			if form.Choices == nil {
				form.Choices = make(map[string][]resource.ActionChoice)
			}
			for _, opt := range field.Options {
				form.Choices[field.Key] = append(form.Choices[field.Key], resource.ActionChoice{
					Value: opt.Value, Label: opt.Label, Labels: maps.Clone(labels[field.Key][opt.Value]),
				})
			}
		}
		field.Options = nil
		field.Initial = nil
		field.Column = ""
		field.Labels = maps.Clone(field.Labels)
		form.Fields[i] = field
	}
	return form
}

func (f *actionInputForm) decodeActionPayload(
	values map[string]any, raw map[string]json.RawMessage,
) (map[string]any, error) {
	switch {
	case raw != nil && values != nil:
		return nil, resource.ErrInvalidQuery
	case raw != nil:
		return validateValues(f.fields, resource.Create, raw, binding.decode)
	default:
		return validateValues(f.fields, resource.Create, values, binding.decodeValue)
	}
}

func actionPreparer[T, I any](
	input *actionInputForm, handler actionHandler[T, I],
) func(map[string]any, map[string]json.RawMessage) (preparedAction[T], error) {
	return func(values map[string]any, raw map[string]json.RawMessage) (preparedAction[T], error) {
		fields, err := input.decodeActionPayload(values, raw)
		if err != nil {
			return nil, err
		}
		var params I
		paramVal := reflect.ValueOf(&params).Elem()
		applyBindings(input.fields, paramVal, fields, resource.Create, false)
		if err := checkFieldRulesValue(input.fields, input.descriptor, resource.Create, paramVal, fields, input.fields); err != nil {
			return nil, err
		}
		return func(ctx context.Context, row T) (map[string]any, error) {
			copied := params
			input.copyActionInputValue(reflect.ValueOf(&copied).Elem())
			return handler(ctx, row, copied)
		}, nil
	}
}

func actionEffectPreparer[T, I any](
	input *actionInputForm, handler actionEffectHandler[T, I],
) func(map[string]any, map[string]json.RawMessage) (preparedEffectAction[T], error) {
	return func(values map[string]any, raw map[string]json.RawMessage) (preparedEffectAction[T], error) {
		fields, err := input.decodeActionPayload(values, raw)
		if err != nil {
			return nil, err
		}
		var params I
		paramVal := reflect.ValueOf(&params).Elem()
		applyBindings(input.fields, paramVal, fields, resource.Create, false)
		if err := checkFieldRulesValue(input.fields, input.descriptor, resource.Create, paramVal, fields, input.fields); err != nil {
			return nil, err
		}
		return func(ctx context.Context, row T) (resource.ActionEffect, error) {
			copied := params
			input.copyActionInputValue(reflect.ValueOf(&copied).Elem())
			return handler(ctx, row, copied)
		}, nil
	}
}

// Give each record its own nullable fields, slices, maps and file buffers. A
// callback cannot change the shared, validated form for the next record in a bulk action.
func (f *actionInputForm) copyActionInputValue(dst reflect.Value) {
	for _, b := range f.fields {
		v := dst.FieldByIndex(b.index)
		if b.field.Nullable {
			if v.IsNil() {
				continue
			}
			value := reflect.New(v.Type().Elem())
			value.Elem().Set(v.Elem())
			v.Set(value)
			v = v.Elem()
		}
		switch typed := v.Interface().(type) {
		case db.JSON[[]string]:
			v.Set(reflect.ValueOf(db.NewJSON(slices.Clone(typed.V))))
		case db.JSON[map[string]string]:
			v.Set(reflect.ValueOf(db.NewJSON(maps.Clone(typed.V))))
		case resource.ActionFileValue:
			typed.Data = slices.Clone(typed.Data)
			v.Set(reflect.ValueOf(typed))
		default:
			if isDBJSONType(v.Type()) {
				if raw, err := json.Marshal(typed); err == nil {
					cloned := reflect.New(v.Type())
					if err := json.Unmarshal(raw, cloned.Interface()); err == nil {
						v.Set(cloned.Elem())
					}
				}
			}
		}
	}
}

func cloneActionFieldMetadata(f resource.Field) resource.Field {
	f.Labels = maps.Clone(f.Labels)
	if f.ActionFile != nil {
		af := *f.ActionFile
		af.MediaTypes = slices.Clone(af.MediaTypes)
		f.ActionFile = &af
	}
	if f.KeyValue != nil {
		kv := *f.KeyValue
		f.KeyValue = &kv
	}
	if f.JSONRepeater != nil {
		f.JSONRepeater = cloneJSONRepeaterConfig(f.JSONRepeater)
	}
	if f.Tags != nil {
		tagsCfg := *f.Tags
		tagsCfg.Suggestions = slices.Clone(tagsCfg.Suggestions)
		f.Tags = &tagsCfg
	}
	if f.Code != nil {
		codeCfg := *f.Code
		f.Code = &codeCfg
	}
	return f
}

func cloneInitialValue(value any) any {
	switch v := value.(type) {
	case []string:
		return slices.Clone(v)
	case map[string]string:
		return maps.Clone(v)
	case []map[string]any:
		out := make([]map[string]any, len(v))
		for i, item := range v {
			out[i] = maps.Clone(item)
		}
		return out
	default:
		return value
	}
}

func (a boundAction[T]) publicInfo() resource.RecordActionInfo {
	info := a.info
	info.Labels = maps.Clone(info.Labels)
	info.ConfirmLabels = maps.Clone(info.ConfirmLabels)
	if info.Form == nil {
		return info
	}
	form := *info.Form
	form.Fields = slices.Clone(form.Fields)
	for i := range form.Fields {
		form.Fields[i] = cloneActionFieldMetadata(form.Fields[i])
	}
	form.Choices = maps.Clone(form.Choices)
	for key, choices := range form.Choices {
		form.Choices[key] = slices.Clone(choices)
		for i := range form.Choices[key] {
			form.Choices[key][i].Labels = maps.Clone(choices[i].Labels)
		}
	}
	form.Rules = copyActionRules(form.Rules)
	form.ChoiceSearch = slices.Clone(form.ChoiceSearch)
	form.Dependencies = slices.Clone(form.Dependencies)
	form.ChoiceFields = slices.Clone(form.ChoiceFields)
	form.InitialValues = maps.Clone(form.InitialValues)
	for key, value := range form.InitialValues {
		form.InitialValues[key] = cloneInitialValue(value)
	}
	info.Form = &form
	return info
}
