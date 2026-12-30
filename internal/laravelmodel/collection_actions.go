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
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

// CollectionAction declares a list command. Keep Run for simple commands.
// Set Apply with Selection, Plan or both for a checked command.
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
	Selection  []SelectionMode
	// Plan calculates consequences without writing or starting work.
	Plan func(context.Context, CollectionInput) (ActionPlan, error)
	// Apply owns the write and the atomic check of PlanVersion.
	Apply func(context.Context, CollectionInput) (resource.ActionEffect, error)
	// Idempotent enables explicit retries. The application must durably
	// deduplicate RequestID and reject mismatched fingerprints.
	Idempotent bool
	// LookupResult returns a prior authorized result, or nil, nil only when
	// this attempt definitely did not run. Return an error if uncertain.
	LookupResult func(context.Context, CollectionAttempt) (*resource.ActionEffect, error)
}

// CollectionActionInfo describes an authorized collection action for the list UI.
type CollectionActionInfo struct {
	Key        string               `json:"key"`
	Label      string               `json:"label"`
	Labels     map[string]string    `json:"labels,omitempty"`
	Title      string               `json:"title,omitempty"`
	Titles     map[string]string    `json:"titles,omitempty"`
	Icon       string               `json:"icon,omitempty"`
	Tooltip    string               `json:"tooltip,omitempty"`
	Danger     bool                 `json:"danger,omitempty"`
	Confirm    bool                 `json:"confirm,omitempty"`
	URL        string               `json:"url"`
	Form       *resource.ActionForm `json:"form,omitempty"`
	Selection  []SelectionMode      `json:"selection,omitempty"`
	Plan       bool                 `json:"plan,omitempty"`
	Idempotent bool                 `json:"idempotent,omitempty"`
	Context    string               `json:"context,omitempty"`
	// AttemptScope remains stable across refreshes for the same operator and tenant.
	AttemptScope string `json:"attemptScope,omitempty"`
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
	for _, a := range bound {
		if a.spec.Apply == nil {
			continue
		}
		s.descriptor.HasCollectionPlans = true
		if len(a.spec.Selection) != 0 && s.options.SelectionSource == nil &&
			(s.options.Targets.CustomList || s.options.Handlers.List != nil ||
				s.options.ListScope != nil && slices.Contains(a.spec.Selection, AllAccessibleRows)) {
			return fmt.Errorf("resource %q collection action %q: set SelectionSource to ResourceSelection() or a custom source",
				s.descriptor.Key, a.spec.Key)
		}
	}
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
		if err := spec.validateCommand(); err != nil {
			return nil, fmt.Errorf("collection action %q: %w", spec.Key, err)
		}
		if seen[spec.Key] {
			return nil, fmt.Errorf("duplicate collection action %q", spec.Key)
		}
		seen[spec.Key] = true
		spec.Selection = slices.Clone(spec.Selection)
		info := CollectionActionInfo{
			Selection:  spec.Selection,
			Plan:       spec.Plan != nil,
			Idempotent: spec.Idempotent,
			Key:        spec.Key,
			Label:      spec.Label,
			Labels:     maps.Clone(spec.Labels),
			Title:      spec.Title,
			Titles:     maps.Clone(spec.Titles),
			Icon:       spec.Icon,
			Tooltip:    spec.Tooltip,
			Danger:     spec.Danger,
			Confirm:    spec.Confirm,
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
			if errors.Is(err, rbac.ErrUnavailable) {
				return nil, err
			}
			if errors.Is(err, resource.ErrForbidden) || errors.Is(err, resource.ErrNotFound) {
				continue
			}
			return nil, err
		}
		cloned := action.info
		cloned.Selection = slices.Clone(cloned.Selection)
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
	if target == nil || target.spec.Run == nil {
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

func (a CollectionAction) validateCommand() error {
	if !identifier.Field.MatchString(a.Key) || strings.TrimSpace(a.Label) == "" {
		return errors.New("requires a valid key and label")
	}
	if a.Apply == nil {
		if a.Run == nil || a.Plan != nil || len(a.Selection) > 0 || a.Idempotent || a.LookupResult != nil {
			return errors.New("requires Run or an Apply handler for Selection or Plan")
		}
		return nil
	}
	if a.Run != nil || (a.Plan == nil && len(a.Selection) == 0) {
		return errors.New("Apply requires Selection or Plan and cannot be combined with Run")
	}
	if a.LookupResult != nil && !a.Idempotent {
		return errors.New("LookupResult requires Idempotent")
	}
	for i, mode := range a.Selection {
		if (mode != SelectedRows && mode != FilteredRows && mode != AllAccessibleRows) || slices.Contains(a.Selection[:i], mode) {
			return fmt.Errorf("invalid or duplicate selection mode %q", mode)
		}
	}
	return nil
}
