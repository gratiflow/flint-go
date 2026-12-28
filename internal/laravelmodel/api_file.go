package laravelmodel

import (
	"context"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/resource"
)

// APIFileKey checks the exact ID, List policy and field against the same live
// row. A second lookup for the key could race a policy change or replacement.
func (s *store[T]) APIFileKey(ctx context.Context, id, key string) (string, error) {
	ctx = db.Writer(ctx)
	row, err := s.managerParent(ctx, id, false)
	if err != nil {
		return "", err
	}
	fp, err := s.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return "", err
	}
	for _, b := range s.fields {
		if b.field.Key == key && b.field.Upload != nil && fp.canRead(b.field) {
			return fileObjectKey(*row, b)
		}
	}
	return "", resource.ErrForbidden
}

// PreflightAPIFile rejects invisible, stale and invalid changes before storing
// bytes. The ordinary Update repeats policy and revision checks under its lock.
func (s *store[T]) PreflightAPIFile(ctx context.Context, id, key string, mutation resource.Mutation) error {
	ctx = db.Writer(ctx)
	row, err := s.managerParent(ctx, id, false)
	if err != nil {
		return err
	}
	if err := s.authorize(ctx, resource.Update, row); err != nil {
		return err
	}
	fp, err := s.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return err
	}
	field, ok := s.fieldByKey(key)
	if !ok || field.Upload == nil || !fp.canUpdate(field) {
		return resource.ErrForbidden
	}
	if err := s.checkRevision(ctx, *row, mutation.Revision); err != nil {
		return err
	}
	_, err = s.validateFor(resource.Update, mutation, fp)
	return err
}
