package laravelmodel

import (
	"context"
	"slices"

	"go.laravel.com/db"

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
		for _, ref := range ordered {
			if err := s.commandRow(tx, op, ref, fields); err != nil {
				return err
			}
		}
		return run(tx)
	})
}

func (s *store[T]) commandRow(ctx context.Context, op resource.Operation, ref resource.RevisionedID, keys []string) error {
	row, err := s.lockBulkUpdate(ctx, ref.ID)
	if err != nil {
		return err
	}
	if err = s.checkVisibility(ctx, &row); err != nil {
		return err
	}
	if err = s.authorize(ctx, resource.List, &row); err != nil {
		return err
	}
	if err = s.authorize(ctx, op, &row); err != nil {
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
	return s.checkRevision(ctx, row, ref.Revision)
}
