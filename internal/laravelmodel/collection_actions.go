package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/featuregate"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/resource"
)

// CollectionAction declares a resource-level command rendered in the list header
// without requiring any row selection.
type CollectionAction struct {
	Key        string
	Label      string
	Labels     map[string]string
	Title      string
	Titles     map[string]string
	Icon       string
	Tooltip    string
	Danger     bool
	Confirm    bool
	Permission string
	Feature    string
	Authorize  func(context.Context) error
	Fields     []resource.Field
	Run        func(context.Context, map[string]any) (resource.ActionEffect, error)
}

// CollectionActionInfo describes an authorized collection action for the list UI.
type CollectionActionInfo struct {
	Key     string               `json:"key"`
	Label   string               `json:"label"`
	Labels  map[string]string    `json:"labels,omitempty"`
	Title   string               `json:"title,omitempty"`
	Titles  map[string]string    `json:"titles,omitempty"`
	Icon    string               `json:"icon,omitempty"`
	Tooltip string               `json:"tooltip,omitempty"`
	Danger  bool                 `json:"danger,omitempty"`
	Confirm bool                 `json:"confirm,omitempty"`
	URL     string               `json:"url"`
	Form    *resource.ActionForm `json:"form,omitempty"`
}

// CollectionActionExecutable is implemented by compiled resources that expose
// list-header collection actions.
type CollectionActionExecutable interface {
	HasCollectionActions() bool
	CollectionActionPermissions() []string
	AuthorizedCollectionActions(ctx context.Context) ([]CollectionActionInfo, error)
	ExecuteCollectionAction(
		ctx context.Context, key string, raw map[string]json.RawMessage, confirmed bool,
	) (resource.ActionEffect, error)
}

type boundCollectionAction struct {
	spec CollectionAction
	info CollectionActionInfo
}

func (s *store[T]) bindCollectionActions() error {
	if len(s.options.CollectionActions) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(s.options.CollectionActions))
	for _, spec := range s.options.CollectionActions {
		if !identifier.Field.MatchString(spec.Key) || strings.TrimSpace(spec.Label) == "" || spec.Run == nil {
			return fmt.Errorf("collection action %q requires a valid key, label and Run handler", spec.Key)
		}
		if seen[spec.Key] {
			return fmt.Errorf("duplicate collection action %q", spec.Key)
		}
		seen[spec.Key] = true
		info := CollectionActionInfo{
			Key:     spec.Key,
			Label:   spec.Label,
			Labels:  maps.Clone(spec.Labels),
			Title:   spec.Title,
			Titles:  maps.Clone(spec.Titles),
			Icon:    spec.Icon,
			Tooltip: spec.Tooltip,
			Danger:  spec.Danger,
			Confirm: spec.Confirm,
		}
		if len(spec.Fields) > 0 {
			formFields := make([]resource.Field, len(spec.Fields))
			for i, f := range spec.Fields {
				f.Create = true
				f.Update = true
				formFields[i] = f
			}
			info.Form = &resource.ActionForm{Fields: formFields}
		}
		s.collectionActions = append(s.collectionActions, boundCollectionAction{
			spec: spec,
			info: info,
		})
	}
	s.descriptor.HasCollectionActions = len(s.collectionActions) > 0
	return nil
}

func (s *store[T]) HasCollectionActions() bool {
	return len(s.collectionActions) > 0
}

func (s *store[T]) CollectionActionPermissions() []string {
	var keys []string
	for _, action := range s.collectionActions {
		if action.spec.Permission != "" {
			keys = append(keys, action.spec.Permission)
		}
	}
	return keys
}

func (s *store[T]) authorizeCollectionAction(ctx context.Context, action boundCollectionAction) error {
	if action.spec.Feature != "" && !featuregate.Active(ctx, action.spec.Feature) {
		return resource.ErrNotFound
	}
	if !accesscheck.AllowsMutation(ctx) {
		return resource.ErrForbidden
	}
	if err := s.Authorize(ctx, resource.List); err != nil {
		return err
	}
	if action.spec.Permission != "" {
		if decision := accesscheck.From(ctx); decision != nil {
			if err := decision.Check(ctx, action.spec.Permission); err != nil {
				return err
			}
		}
	}
	if action.spec.Authorize != nil {
		if err := action.spec.Authorize(writeAuthorityContext(ctx)); err != nil {
			return err
		}
	}
	return nil
}

func (s *store[T]) AuthorizedCollectionActions(ctx context.Context) ([]CollectionActionInfo, error) {
	if len(s.collectionActions) == 0 || !accesscheck.AllowsMutation(ctx) {
		return nil, nil
	}
	var out []CollectionActionInfo
	for _, action := range s.collectionActions {
		if err := s.authorizeCollectionAction(ctx, action); err != nil {
			if errors.Is(err, resource.ErrForbidden) || errors.Is(err, resource.ErrNotFound) {
				continue
			}
			return nil, err
		}
		cloned := action.info
		cloned.Labels = maps.Clone(cloned.Labels)
		cloned.Titles = maps.Clone(cloned.Titles)
		if cloned.Form != nil {
			f := *cloned.Form
			f.Fields = slices.Clone(f.Fields)
			cloned.Form = &f
		}
		out = append(out, cloned)
	}
	return out, nil
}

func (s *store[T]) ExecuteCollectionAction(
	ctx context.Context, key string, raw map[string]json.RawMessage, confirmed bool,
) (resource.ActionEffect, error) {
	var target *boundCollectionAction
	for i := range s.collectionActions {
		if s.collectionActions[i].spec.Key == key {
			target = &s.collectionActions[i]
			break
		}
	}
	if target == nil {
		return resource.ActionEffect{}, resource.ErrNotFound
	}
	if err := s.authorizeCollectionAction(ctx, *target); err != nil {
		return resource.ActionEffect{}, err
	}
	if target.spec.Confirm && len(target.spec.Fields) == 0 && !confirmed {
		return resource.ActionEffect{}, &resource.ValidationError{Fields: map[string]string{formErrorKey: "Confirmation is required."}}
	}
	values, err := decodeSimpleFieldValues(target.spec.Fields, raw)
	if err != nil {
		return resource.ActionEffect{}, err
	}
	return target.spec.Run(writeAuthorityContext(ctx), values)
}

// decodeSimpleFieldValues validates and decodes plain form-action inputs against
// a declared slice of resource.Field definitions.
func decodeSimpleFieldValues(fields []resource.Field, raw map[string]json.RawMessage) (map[string]any, error) {
	if len(fields) == 0 {
		return map[string]any{}, nil
	}
	out := make(map[string]any, len(fields))
	problems := make(map[string]string)
	for _, f := range fields {
		data, provided := raw[f.Key]
		trimmed := strings.TrimSpace(string(data))
		empty := !provided || trimmed == "" || trimmed == jsonNullLiteral || trimmed == `""`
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
		var val any
		switch f.Kind {
		case resource.Boolean:
			var b bool
			if err := json.Unmarshal(data, &b); err != nil {
				problems[f.Key] = "Provide a valid boolean value."
				continue
			}
			val = b
		case resource.Integer:
			var n int64
			if err := json.Unmarshal(data, &n); err != nil {
				problems[f.Key] = "Provide a valid whole number."
				continue
			}
			val = n
		default:
			var str string
			if err := json.Unmarshal(data, &str); err != nil {
				problems[f.Key] = "Provide a valid text value."
				continue
			}
			if f.Required && strings.TrimSpace(str) == "" {
				problems[f.Key] = "This field is required."
				continue
			}
			val = str
		}
		out[f.Key] = val
	}
	if len(problems) > 0 {
		return nil, &resource.ValidationError{Fields: problems}
	}
	return out, nil
}
