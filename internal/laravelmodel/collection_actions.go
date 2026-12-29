package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	spec  CollectionAction
	input MapActionFields
	info  CollectionActionInfo
}

func (s *store[T]) bindCollectionActions() error {
	bound, err := compileCollectionActions(s.options.CollectionActions)
	if err != nil {
		return err
	}
	s.collectionActions = bound
	s.descriptor.HasCollectionActions = len(bound) > 0
	return nil
}

func compileCollectionActions(specs []CollectionAction) ([]boundCollectionAction, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(specs))
	out := make([]boundCollectionAction, 0, len(specs))
	for _, spec := range specs {
		if !identifier.Field.MatchString(spec.Key) || strings.TrimSpace(spec.Label) == "" || spec.Run == nil {
			return nil, fmt.Errorf("collection action %q requires a valid key, label and Run handler", spec.Key)
		}
		if seen[spec.Key] {
			return nil, fmt.Errorf("duplicate collection action %q", spec.Key)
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
		input, err := CompileMapActionFields(spec.Fields, true)
		if err != nil {
			return nil, fmt.Errorf("collection action %q: %w", spec.Key, err)
		}
		out = append(out, boundCollectionAction{
			spec:  spec,
			input: input,
			info:  info,
		})
	}
	return out, nil
}

func (s *store[T]) HasCollectionActions() bool {
	return len(s.collectionActions) > 0
}

func (s *store[T]) CollectionActionPermissions() []string {
	return collectionActionPermissionsFor(s.collectionActions)
}

func collectionActionPermissionsFor(actions []boundCollectionAction) []string {
	var keys []string
	for _, action := range actions {
		if action.spec.Permission != "" {
			keys = append(keys, action.spec.Permission)
		}
	}
	return keys
}

func authorizeCollectionActionFor(
	ctx context.Context, authorizeList func(context.Context) error, action boundCollectionAction,
) error {
	if action.spec.Feature != "" && !featuregate.Active(ctx, action.spec.Feature) {
		return resource.ErrNotFound
	}
	if !accesscheck.AllowsMutation(ctx) {
		return resource.ErrForbidden
	}
	if err := authorizeList(ctx); err != nil {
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
	return authorizedCollectionActionsFor(ctx, s.collectionActions, func(ctx context.Context) error {
		return s.Authorize(ctx, resource.List)
	})
}

func authorizedCollectionActionsFor(
	ctx context.Context, actions []boundCollectionAction, authorizeList func(context.Context) error,
) ([]CollectionActionInfo, error) {
	if len(actions) == 0 || !accesscheck.AllowsMutation(ctx) {
		return nil, nil
	}
	var out []CollectionActionInfo
	for _, action := range actions {
		if err := authorizeCollectionActionFor(ctx, authorizeList, action); err != nil {
			if errors.Is(err, resource.ErrForbidden) || errors.Is(err, resource.ErrNotFound) {
				continue
			}
			return nil, err
		}
		cloned := action.info
		cloned.Labels = maps.Clone(cloned.Labels)
		cloned.Titles = maps.Clone(cloned.Titles)
		cloned.Form = action.input.Form()
		out = append(out, cloned)
	}
	return out, nil
}

func (s *store[T]) ExecuteCollectionAction(
	ctx context.Context, key string, raw map[string]json.RawMessage, confirmed bool,
) (resource.ActionEffect, error) {
	return executeCollectionActionFor(ctx, s.collectionActions, func(ctx context.Context) error {
		return s.Authorize(ctx, resource.List)
	}, key, raw, confirmed)
}

func executeCollectionActionFor(
	ctx context.Context, actions []boundCollectionAction, authorizeList func(context.Context) error,
	key string, raw map[string]json.RawMessage, confirmed bool,
) (resource.ActionEffect, error) {
	var target *boundCollectionAction
	for i := range actions {
		if actions[i].spec.Key == key {
			target = &actions[i]
			break
		}
	}
	if target == nil {
		return resource.ActionEffect{}, resource.ErrNotFound
	}
	if err := authorizeCollectionActionFor(ctx, authorizeList, *target); err != nil {
		return resource.ActionEffect{}, err
	}
	if target.spec.Confirm && len(target.spec.Fields) == 0 && !confirmed {
		return resource.ActionEffect{}, &resource.ValidationError{Fields: map[string]string{formErrorKey: "Confirmation is required."}}
	}
	values, err := target.input.Decode(raw)
	if err != nil {
		return resource.ActionEffect{}, err
	}
	return target.spec.Run(writeAuthorityContext(ctx), values)
}
