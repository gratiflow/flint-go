package laravelmodel

import (
	"cmp"
	"context"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/resource"
)

// SelectionQuery describes the effective list without pagination. Filters
// include defaults except for AllAccessibleRows. IDs are set only for SelectedRows.
type SelectionQuery struct {
	Mode        SelectionMode
	Filters     map[string]string
	TrashedMode resource.TrashedMode
	IDs         []string
}

// SelectionSource synchronously yields the complete matching IDs, strictly
// increasing (numeric keys by value, string keys by byte order). Close any
// cursor before calling yield: it issues SQL. Stop on the first error.
type SelectionSource func(context.Context, SelectionQuery, func([]string) error) error

type selectionReader[T any] struct {
	store   *store[T]
	builder *model.Builder[T]
	fields  resolvedFieldPolicy
	refs    []resource.RevisionedID
	writer  *selectionWriter
	last    string
}

func (s *store[T]) prepareSelection(
	ctx context.Context, cfg SelectionStorage, mode SelectionMode, query collectionList, refs []resource.RevisionedID,
) (*Selection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := s.Authorize(ctx, resource.List); err != nil {
		return nil, err
	}
	w := newSelectionWriter(mode, cfg)
	reader := selectionReader[T]{store: s, writer: w}
	complete := false
	defer func() {
		if !complete {
			w.close()
		}
	}()
	request, err := reader.prepare(ctx, query, refs)
	if err != nil {
		return nil, err
	}
	if err = reader.collect(ctx, request); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if mode == SelectedRows && w.count != len(refs) {
		return nil, ErrPlanChanged
	}
	if err = w.finish(); err != nil {
		return nil, err
	}
	complete = true
	return w.Selection, nil
}

func (r *selectionReader[T]) prepare(
	ctx context.Context, q collectionList, refs []resource.RevisionedID,
) (SelectionQuery, error) {
	var request SelectionQuery
	request.Mode = r.writer.mode
	switch request.Mode {
	case SelectedRows:
		if len(refs) == 0 {
			return request, resource.ErrInvalidQuery
		}
		if len(refs) > r.writer.cfg.MaxRows {
			return request, selectionLimit()
		}
		r.refs = slices.Clone(refs)
		for _, ref := range r.refs {
			if !r.store.validBatchID(ref.ID) {
				return request, resource.ErrInvalidQuery
			}
		}
		slices.SortFunc(r.refs, func(a, b resource.RevisionedID) int { return r.compare(a.ID, b.ID) })
		request.IDs = make([]string, len(refs))
		for i, ref := range r.refs {
			if i > 0 && r.refs[i-1].ID == ref.ID {
				return request, resource.ErrInvalidQuery
			}
			request.IDs[i] = ref.ID
		}
	case FilteredRows, AllAccessibleRows:
		if len(refs) > 0 {
			return request, resource.ErrInvalidQuery
		}
	default:
		return request, resource.ErrInvalidQuery
	}
	s := r.store
	filters, trash, err := s.trashFilter(q.Filters)
	if err != nil {
		return request, err
	}
	request.TrashedMode = trash
	r.fields, err = s.schemaFieldPolicy(ctx)
	if err != nil {
		return request, err
	}
	if request.Mode == AllAccessibleRows {
		if s.widget != nil {
			request.Filters = s.widget.Required()
		}
		r.builder, err = s.filterForMode(ctx, nil, trash, r.fields)
		return request, err
	}
	request.Filters, err = s.effectiveFiltersFor(filters, r.fields)
	if err != nil {
		return request, err
	}
	applied, err := s.appliedConditions(request.Filters, trash, r.fields)
	if err != nil {
		return request, err
	}
	if applied != q.Applied {
		return request, ErrPlanChanged
	}
	r.builder, err = s.listQueryForMode(ctx, filters, trash, r.fields)
	if s.widget != nil {
		maps.Copy(request.Filters, s.widget.required)
	}
	return request, err
}

func (r *selectionReader[T]) compare(a, b string) int {
	if r.store.key.typ.Kind() == reflect.String {
		return strings.Compare(a, b)
	}
	x, _ := strconv.ParseInt(a, 10, 64)
	y, _ := strconv.ParseInt(b, 10, 64)
	return cmp.Compare(x, y)
}

func (r *selectionReader[T]) collect(ctx context.Context, request SelectionQuery) error {
	if source := r.store.options.SelectionSource; source != nil {
		var failure error
		emitted := false
		err := source(ctx, request, func(ids []string) error {
			emitted = true
			if failure == nil {
				failure = r.checkIDs(ctx, ids)
			}
			return failure
		})
		if failure != nil {
			return failure
		}
		if emitted || err != errResourceSelection { //nolint:errorlint // A wrapped or joined source failure must never expand the list.
			return err
		}
	}
	if request.Mode == SelectedRows {
		return r.checkIDs(ctx, request.IDs)
	}
	return r.scan(ctx)
}

// scan uses keyset pages so each cursor closes before authorization hooks.
// The database orders its own key under its native collation.
func (r *selectionReader[T]) scan(ctx context.Context) error {
	key := r.store.key.field.Column
	base := r.builder.Reorder().OrderBy(key).Limit(selectionBatchSize)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		query := base
		if r.last != "" {
			query = query.Where(key, ">", r.last)
		}
		rows, err := query.Get(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			id, err := r.store.id(reflect.ValueOf(row))
			if err != nil {
				return err
			}
			if id == r.last {
				return resource.ErrInvalidQuery
			}
			if err = r.accept(ctx, id, row); err != nil {
				return err
			}
		}
		if len(rows) < selectionBatchSize {
			return nil
		}
	}
}

func (r *selectionReader[T]) checkIDs(ctx context.Context, ids []string) error {
	for batch := range slices.Chunk(ids, selectionBatchSize) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(batch) > r.writer.cfg.MaxRows-r.writer.count {
			return selectionLimit()
		}
		refs := make([]resource.RevisionedID, len(batch))
		last := r.last
		for i, id := range batch {
			if !r.store.validBatchID(id) || last != "" && r.compare(last, id) >= 0 {
				return resource.ErrInvalidQuery
			}
			if r.refs != nil {
				idx := r.writer.count + i
				if idx >= len(r.refs) || id != r.refs[idx].ID {
					return ErrPlanChanged
				}
			}
			refs[i].ID = id
			last = id
		}
		rows, err := r.store.selectionRows(ctx, r.builder, refs)
		if err != nil {
			return err
		}
		for _, id := range batch {
			row, ok := rows[id]
			if !ok {
				return ErrPlanChanged
			}
			if err = r.accept(ctx, id, row); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (r *selectionReader[T]) accept(ctx context.Context, id string, row T) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ref := resource.RevisionedID{ID: id, Revision: r.store.historyRevision(row)}
	if err := r.store.authorize(ctx, resource.List, &row); err != nil {
		return err
	}
	if _, err := r.store.recordFieldPolicy(ctx, r.fields, row); err != nil {
		return err
	}
	if r.refs != nil && ref.Revision != r.refs[r.writer.count].Revision {
		return ErrPlanChanged
	}
	r.last = id
	return r.writer.appendRef(ref)
}
