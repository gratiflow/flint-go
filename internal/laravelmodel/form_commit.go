package laravelmodel

import (
	"context"
	"errors"
	"reflect"

	"github.com/gratiflow/flint-go/resource"
)

func (s *store[T]) prepareCreate(
	ctx context.Context, row *T, changes map[string]any, input resource.Mutation,
) ([]groupWriter[T], error) {
	if !s.HasReactiveForm() {
		return nil, s.checkGroups(input, nil)
	}
	q, err := s.writeScope(ctx, resource.Create)
	if err != nil {
		return nil, err
	}
	if err = s.checkMutationConnection(ctx, q); err != nil {
		return nil, err
	}
	if err := s.validateRelations(ctx, changes); err != nil {
		return nil, err
	}
	fp, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return nil, err
	}
	draft := Draft[T]{Current: *row, Saving: true}
	_, writes, err := s.resolveDraftFor(ctx, &draft, input, changes, nil, fp)
	if errors.Is(err, errGroupChanged) {
		return nil, resource.ErrInvalidQuery
	}
	*row = draft.Current
	return writes, err
}

// All regular updates, actions and bulk changes enter through this hook.
// A change to a driver also revalidates values omitted from the patch.
func (s *store[T]) prepareUpdate(
	input resource.Mutation, candidate *T,
) func(context.Context, T, map[string]any) (func(context.Context, T) error, error) {
	return func(ctx context.Context, original T, changes map[string]any) (func(context.Context, T) error, error) {
		if len(s.many) == 0 && len(changes) == 0 && len(input.Repeaters) == 0 && len(input.Removed) == 0 {
			return nil, nil
		}
		if !s.HasReactiveForm() {
			if candidate != nil {
				*candidate = s.applyCandidate(original, nil, resource.Update, changes)
			}
			return nil, s.validateUpdateCandidate(ctx, original, candidate, changes)
		}
		fp, err := s.effectiveFieldPolicy(ctx, &original)
		if err != nil {
			return nil, err
		}
		draft := Draft[T]{Current: original, Original: &original, Saving: true}
		s.assign(reflect.ValueOf(&draft.Current).Elem(), changes, resource.Update, true)
		if err := s.checkDriverChoices(ctx, draft.Current, s.formDependencies(), true); err != nil {
			return nil, err
		}
		_, writes, err := s.resolveDraftFor(ctx, &draft, input, changes, nil, fp)
		if errors.Is(err, errGroupChanged) {
			return nil, s.collectionConflict(ctx, &original)
		}
		if err != nil {
			return nil, err
		}
		if candidate == nil {
			s.dropUnchanged(original, changes)
		}
		if len(changes) == 0 && len(writes) == 0 {
			return nil, nil
		}
		if err := s.validateUpdateCandidate(ctx, original, &draft.Current, changes); err != nil {
			return nil, err
		}
		if candidate != nil {
			*candidate = draft.Current
		}
		if len(writes) == 0 {
			return nil, nil
		}
		return func(tx context.Context, parent T) error { return persistGroups(tx, parent, writes) }, nil
	}
}
