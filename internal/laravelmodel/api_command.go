package laravelmodel

import (
	"context"
	"slices"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/resource"
)

// CommandModel supplies the lock and authorization boundaries for explicit
// multi-record and host-defined REST commands.
type CommandModel interface {
	APIActionFields(key string) []string
	APITransaction(ctx context.Context, op resource.Operation, refs []resource.RevisionedID, fields []string,
		run func(context.Context) error) error
}

func (s *store[T]) APIActionFields(key string) []string {
	a := s.recordAction(key)
	if a == nil {
		return nil
	}
	var keys []string
	for _, b := range a.outputs {
		keys = append(keys, b.field.Key)
	}
	return keys
}

// APITransaction preflights the complete selection on the model connection.
// Ordinary per-row writers repeat revision, policy and validation checks.
func (s *store[T]) APITransaction(ctx context.Context, op resource.Operation, refs []resource.RevisionedID,
	fields []string, run func(context.Context) error,
) error {
	ordered, err := s.validBatch(refs)
	if err != nil {
		return err
	}
	if err = s.Authorize(ctx, resource.List); err != nil {
		return err
	}
	ctx, err = s.writeContext(ctx)
	if err != nil {
		return err
	}
	return db.Transaction(ctx, func(tx context.Context) error {
		rows, err := s.lockActiveAPISelection(tx, ordered)
		if err != nil {
			return err
		}
		for _, ref := range ordered {
			row, err := s.apiSelectionRow(tx, rows, ref.ID)
			if err != nil {
				return err
			}
			if err := s.commandRow(tx, op, row, ref.Revision, fields); err != nil {
				return err
			}
		}
		return run(tx)
	})
}

func (s *store[T]) lockActiveAPISelection(ctx context.Context, refs []resource.RevisionedID) (map[string]T, error) {
	if err := s.Authorize(ctx, resource.List); err != nil {
		return nil, err
	}
	q, err := s.mutationScope(ctx)
	if err != nil {
		return nil, err
	}
	return s.lockAPISelection(ctx, s.trashScope(q, false), refs)
}

// Lock the visible selection together after collection admission. Callers
// still check each requested ID, its row policy and its revision.
func (s *store[T]) lockAPISelection(
	ctx context.Context, q *model.Builder[T], refs []resource.RevisionedID,
) (map[string]T, error) {
	q, err := s.visible(ctx, q)
	if err != nil {
		return nil, err
	}
	return s.selectionRows(ctx, q.Reorder().OrderBy(s.key.field.Column).LockForUpdate(), refs)
}

func (s *store[T]) apiSelectionRow(ctx context.Context, rows map[string]T, id string) (T, error) {
	var empty T
	row, ok := rows[id]
	if !ok {
		return empty, resource.ErrNotFound
	}
	if err := s.checkVisibility(ctx, &row); err != nil {
		return empty, err
	}
	if err := s.authorize(ctx, resource.List, &row); err != nil {
		return empty, err
	}
	return row, nil
}

func (s *store[T]) commandRow(ctx context.Context, op resource.Operation, row T, revision string, keys []string) error {
	if err := s.authorize(ctx, op, &row); err != nil {
		return err
	}
	if op == resource.Update {
		fp, err := s.effectiveFieldPolicy(ctx, &row)
		if err != nil {
			return err
		}
		for _, b := range s.fields {
			if slices.Contains(keys, b.field.Key) && !fp.canUpdate(b.field) {
				return resource.ErrForbidden
			}
		}
	}
	return s.checkRevision(ctx, row, revision)
}
