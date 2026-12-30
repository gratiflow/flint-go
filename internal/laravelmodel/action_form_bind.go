package laravelmodel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/resource"
)

func (s *store[T]) actionSource(f resource.Field) (resource.Field, error) {
	i := slices.IndexFunc(s.fields, func(b binding) bool { return b.field.Key == f.ActionSource })
	if i < 0 {
		return resource.Field{}, fmt.Errorf("unknown resource field %q", f.ActionSource)
	}
	b := s.fields[i]
	if b.relation || b.projection != nil || b.aggregate || b.field.Kind != f.Kind || b.field.Read != f.Read ||
		unsupportedActionEditor(f) || f.Column != "" && f.Column != f.Key {
		return resource.Field{}, fmt.Errorf("incompatible resource field %q", f.ActionSource)
	}
	if f.Kind == resource.JSONRepeater && !compatibleActionRepeater(b.field.JSONRepeater, f.JSONRepeater) {
		return resource.Field{}, fmt.Errorf("incompatible nested fields for %q", f.ActionSource)
	}
	if f.Kind == resource.Select || f.Kind == resource.MultiSelect {
		if (len(b.choices) == 0) != (len(f.Options) == 0) {
			return resource.Field{}, fmt.Errorf("cannot change choice source for %q", f.ActionSource)
		}
		for _, option := range f.Options {
			if _, found := b.choices[option.Value]; !found {
				return resource.Field{}, fmt.Errorf("unknown resource choice for %q", f.ActionSource)
			}
		}
	}
	return b.field, validateActionSource(b.field)
}

func (a ActionBuilder[T, I, H]) resolvedChoices() ([]string, error) {
	if a.resolver == nil {
		return nil, nil
	}
	if !a.withForm || a.info.Bulk || (a.resolver.Resolve == nil) == (a.resolver.Handler == nil) {
		return nil, fmt.Errorf("action %q needs a single-record form and exactly one resolver", a.info.Key)
	}
	return a.resolver.ChoiceFields, nil
}

func bindActionForm[T, I any](a *boundAction[T], s *store[T], input *actionInputForm, r *ActionFormResolver[T, I]) error {
	fields := make(map[string]binding, len(input.fields))
	form := a.info.Form
	for _, b := range input.fields {
		f := b.field
		if f.Component != "" && (a.info.Bulk || f.Kind == resource.Password || f.Kind == resource.ActionFile) {
			return fmt.Errorf("unsupported action component for %q", f.Key)
		}
		if f.ActionSource != "" {
			if a.info.Bulk {
				return fmt.Errorf("field %q: reuse requires a single-record form", f.Key)
			}
			source, err := s.actionSource(f)
			if err != nil {
				return err
			}
			a.sources = append(a.sources, source)
		}
		if f.Kind != resource.Password && f.Kind != resource.ActionFile &&
			(f.JSONRepeater == nil || supportedActionRepeater(f.JSONRepeater)) {
			fields[f.Key] = b
		}
	}
	if r == nil {
		return nil
	}
	if err := r.configure(a, fields); err != nil {
		return err
	}
	a.resolve = func(ctx context.Context, row T, req ActionFormRequest) (ActionFormState, error) {
		var in ActionFormInput[T, I]
		in.Record, in.Changed, in.Submitting = row, req.Changed, req.submitting
		values, err := input.draft(form, req, reflect.ValueOf(&in.Input).Elem())
		if err != nil {
			return ActionFormState{}, err
		}
		in.Values = maps.Clone(values)
		state, err := r.call(ctx, req.Request, in)
		if err != nil {
			return ActionFormState{}, err
		}
		if err := state.check(fields, form, values, req); err != nil {
			return ActionFormState{}, err
		}
		return state, nil
	}
	return nil
}

func (r *ActionFormResolver[T, I]) configure(a *boundAction[T], fields map[string]binding) error {
	form := a.info.Form
	for i, key := range r.Dependencies {
		if _, ok := fields[key]; !ok || slices.Contains(r.Dependencies[:i], key) {
			return fmt.Errorf("invalid form dependency %q", key)
		}
	}
	for i, key := range r.ChoiceFields {
		f := fields[key].field
		if (f.Kind != resource.Select && f.Kind != resource.MultiSelect) ||
			a.choiceLoaders[key] != nil || slices.Contains(r.ChoiceFields[:i], key) {
			return fmt.Errorf("invalid resolved choice field %q", key)
		}
		// The dialog must not receive a superset of the authorized choices.
		delete(form.Choices, key)
		delete(form.InitialValues, key)
	}
	form.HasResolver = true
	form.Dependencies = r.Dependencies
	form.ChoiceFields = r.ChoiceFields
	return nil
}

// Initial values and edits may be incomplete. Never relax upper bounds
// or modify the compiled fields shared with the final command.
func (b binding) actionDraftBinding() binding {
	b.field.Required = false
	b.field.MinItems = 0
	if b.field.JSONRepeater != nil {
		cfg := *b.field.JSONRepeater
		cfg.MinItems = 0
		cfg.Fields = slices.Clone(cfg.Fields)
		for i := range cfg.Fields {
			cfg.Fields[i].Required = false
		}
		b.field.JSONRepeater = &cfg
	}
	return b
}

// A draft is incomplete by design. Require a declared key and a compatible
// value, but leave required-field and cross-field validation to submission.
func (f *actionInputForm) draft(form *resource.ActionForm, req ActionFormRequest, dst reflect.Value) (map[string]any, error) {
	if req.Changed != "" && !slices.Contains(form.Dependencies, req.Changed) {
		return nil, resource.ErrInvalidQuery
	}
	typed := make(map[string]any)
	values := make(map[string]any)
	for _, b := range f.fields {
		key := b.field.Key
		if !slices.Contains(form.Dependencies, key) && !slices.Contains(form.ChoiceFields, key) {
			continue
		}
		raw, present := req.Values[key]
		val, provided := req.typed[key]
		if !present && !provided {
			continue
		}
		if present && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || provided && val == nil {
			values[key] = nil
			continue
		}
		b = b.actionDraftBinding()
		var problem fieldProblem
		if present {
			val, problem = b.decode(raw, true, resource.Create)
		} else {
			val, problem = b.decodeValue(val, true, resource.Create)
		}
		if problem.code != "" {
			return nil, codedValidation(map[string]fieldProblem{key: problem})
		}
		typed[b.field.Column] = val
		values[key] = b.initialFormValue(val)
	}
	if !req.submitting && len(values) != len(req.Values) {
		return nil, resource.ErrInvalidQuery
	}
	applyBindings(f.fields, dst, typed, resource.Create, false)
	return values, nil
}

func (s *ActionFormState) check(
	fields map[string]binding, form *resource.ActionForm, values map[string]any, req ActionFormRequest,
) error {
	s.Errors = maps.Clone(s.Errors)
	for key, msg := range s.Errors {
		if _, ok := fields[key]; !ok && key != formErrorKey || strings.TrimSpace(msg) == "" {
			return fmt.Errorf("invalid form error for %q", key)
		}
	}
	for _, key := range s.Clear {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("invalid form reset for %q", key)
		}
		if req.submitting && req.hasValue(key) {
			s.invalid(key)
		}
	}
	if req.submitting || req.Changed != "" {
		s.Values = nil
	}
	s.Values = maps.Clone(s.Values)
	for key, value := range s.Values {
		b, ok := fields[key]
		if !ok || slices.Contains(s.Clear, key) {
			return fmt.Errorf("invalid form value for %q", key)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		decoded, problem := b.actionDraftBinding().decode(raw, true, resource.Create)
		if problem.code != "" {
			return fmt.Errorf("invalid form value for %q: %s", key, problem.message)
		}
		values[key] = b.initialFormValue(decoded)
		s.Values[key] = values[key]
	}
	return s.checkChoices(fields, form.ChoiceFields, values, req.submitting)
}

func (s *ActionFormState) checkChoices(
	fields map[string]binding, keys []string, values map[string]any, submitting bool,
) error {
	if len(s.Choices) != len(keys) {
		return fmt.Errorf("expected choices for %v", keys)
	}
	for _, key := range keys {
		choices, ok := s.Choices[key]
		if !ok || choices == nil || len(choices) > 250 {
			return fmt.Errorf("invalid form choices for %q", key)
		}
		allowed := make(map[string]bool, len(choices))
		for _, c := range choices {
			_, duplicate := allowed[c.Value]
			if strings.TrimSpace(c.Value) == "" || strings.ContainsRune(c.Value, 0) || strings.TrimSpace(c.Label) == "" || duplicate ||
				fields[key].choices != nil && fields[key].choices[c.Value] == "" {
				return fmt.Errorf("invalid form option for %q", key)
			}
			allowed[c.Value] = !c.Disabled
		}
		// Draft validity changes with local visibility and editability rules.
		// Reserve draft Errors for explicit decisions by the application.
		if !submitting {
			s.filterChoiceDefaults(key, allowed)
			continue
		}
		switch selected := values[key].(type) {
		case string:
			if !allowed[selected] {
				s.invalid(key)
			}
		case []string:
			if slices.ContainsFunc(selected, func(id string) bool { return !allowed[id] }) {
				s.invalid(key)
			}
		case nil:
		default:
			return fmt.Errorf("invalid selection for %q", key)
		}
	}
	return nil
}

// Only disclose defaults for options that the application made visible.
// A disabled option is still visible and keeps its label and reason.
func (s *ActionFormState) filterChoiceDefaults(key string, options map[string]bool) {
	hidden := func(id string) bool { _, visible := options[id]; return !visible }
	switch v := s.Values[key].(type) {
	case string:
		if hidden(v) {
			delete(s.Values, key)
		}
	case []string:
		s.Values[key] = slices.DeleteFunc(slices.Clone(v), hidden)
	}
}

func (req ActionFormRequest) hasValue(key string) bool {
	if raw, ok := req.Values[key]; ok {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return true
		}
		return hasFormValue(value)
	}
	return hasFormValue(req.typed[key])
}

func hasFormValue(value any) bool {
	v := reflect.Indirect(reflect.ValueOf(value))
	switch v.Kind() {
	case reflect.Invalid:
		return false
	case reflect.Slice, reflect.Map, reflect.String:
		return v.Len() > 0
	default:
		return true
	}
}

func (s *ActionFormState) invalid(key string) {
	if s.Errors == nil {
		s.Errors = make(map[string]string)
	}
	if s.Errors[key] == "" {
		s.Errors[key] = invalidChoice().message
	}
}
