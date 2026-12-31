package laravelmodel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/resource"
)

// MapActionFields keeps the map-based handler contract for panel and collection commands.
type MapActionFields struct {
	fields     []binding
	collection bool
}

// CompileMapActionFields binds supported controls to the same types and choice
// checks as typed action inputs. Legacy collection multiselects take one key.
func CompileMapActionFields(fields []resource.Field, collection bool) (MapActionFields, error) {
	if err := validateTextTools(fields, false); err != nil {
		return MapActionFields{}, err
	}
	m := MapActionFields{fields: make([]binding, len(fields)), collection: collection}
	seen := make(map[string]bool, len(fields))
	for i, f := range fields {
		if f.ActionSource != "" {
			return MapActionFields{}, fmt.Errorf("input %q: field reuse requires a record action", f.Key)
		}
		if !identifier.Field.MatchString(f.Key) || seen[f.Key] {
			return MapActionFields{}, fmt.Errorf("invalid or duplicate input %q", f.Key)
		}
		seen[f.Key] = true
		f.Create, f.Update = true, true
		if collection && f.Kind == resource.MultiSelect && !f.CollectionAsSlice {
			f.Kind, f.ChoiceMode = resource.Select, ""
		}
		b := binding{field: cloneActionFieldMetadata(f)}
		switch f.Kind {
		case resource.Password, resource.Select, resource.MultiSelect:
			if !actionControlFor(f, false) || f.Kind == resource.Password && f.Initial != nil {
				return MapActionFields{}, fmt.Errorf("unsupported action input %q", f.Key)
			}
			b.field.Options = slices.Clone(f.Options)
			b.typ = reflect.TypeFor[string]()
			if f.Kind == resource.MultiSelect {
				b.typ = reflect.TypeFor[db.JSON[[]string]]()
			}
			choices, err := compileChoiceOptions(f, b.typ)
			if err != nil {
				return MapActionFields{}, fmt.Errorf("input %q: %w", f.Key, err)
			}
			b.choices = choices
		}
		m.fields[i] = b
	}
	return m, nil
}

// Form builds a fresh descriptor for the client without retaining user input.
func (m MapActionFields) Form() *resource.ActionForm {
	if len(m.fields) == 0 {
		return nil
	}
	return (&actionInputForm{fields: m.fields}).actionForm(nil, nil)
}

// Decode validates all fields before dispatching a map-based command.
func (m MapActionFields) Decode(raw map[string]json.RawMessage) (map[string]any, error) {
	if len(m.fields) == 0 {
		return map[string]any{}, nil
	}
	out := make(map[string]any, len(m.fields))
	problems := make(map[string]string)
	for _, b := range m.fields {
		f := b.field
		data, provided := raw[f.Key]
		trimmed := strings.TrimSpace(string(data))
		empty := !provided || trimmed == "" || trimmed == "null" || trimmed == `""`
		if empty {
			if f.Required && f.Kind != resource.Boolean {
				problems[f.Key] = fieldRequiredMessage
				continue
			}
			if f.Kind == resource.Boolean {
				out[f.Key] = false
			}
			continue
		}
		val, problem := m.decodeFieldValue(b, data)
		if problem != "" {
			problems[f.Key] = problem
			continue
		}
		out[f.Key] = val
	}
	if len(problems) > 0 {
		return nil, &resource.ValidationError{Fields: problems}
	}
	return out, nil
}

func (m MapActionFields) decodeFieldValue(b binding, data json.RawMessage) (any, string) {
	f := b.field
	if b.typ != nil {
		value, problem := b.decode(data, true, resource.Create)
		if problem.code != "" {
			return nil, problem.message
		}
		if wrapped, ok := value.(db.JSON[[]string]); ok {
			return wrapped.V, ""
		}
		return value, ""
	}
	// Keep the original text contract of collection fields outside the
	// shared controls. Panel actions also accept floats, tags and JSON.
	if m.collection && f.Kind != resource.Boolean && f.Kind != resource.Integer {
		return decodeActionText(f, data)
	}
	switch f.Kind {
	case resource.Boolean:
		var b bool
		if err := json.Unmarshal(data, &b); err != nil {
			return nil, "Provide a valid boolean value."
		}
		return b, ""
	case resource.Integer:
		var n int64
		if err := json.Unmarshal(data, &n); err != nil {
			return nil, "Provide a valid whole number."
		}
		return n, ""
	case resource.Float:
		var v float64
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, "Provide a valid number."
		}
		return v, ""
	case resource.Tags:
		var items []string
		if err := json.Unmarshal(data, &items); err != nil {
			return nil, "Provide a valid list of values."
		}
		return items, ""
	case resource.JSON, resource.JSONObject, resource.KeyValue, resource.JSONRepeater:
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, "Provide valid JSON."
		}
		return v, ""
	default:
		return decodeActionText(f, data)
	}
}

func decodeActionText(f resource.Field, data json.RawMessage) (any, string) {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, "Provide a valid text value."
	}
	if f.Required && strings.TrimSpace(s) == "" {
		return nil, fieldRequiredMessage
	}
	return s, ""
}
