package laravelmodel

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/resource"
)

// ErrInvalidResolverID marks a malformed host response, retaining the query
// error classification for Go callers while distinguishing it from user input.
var ErrInvalidResolverID = fmt.Errorf("import: invalid unique resolver ID: %w", resource.ErrInvalidQuery)

// Leave room for resource predicates under driver parameter limits.
const uniqueBatchSize = 512

type uniqueCheck struct {
	column    *importColumn
	pending   map[any][]uniqueTarget
	values    []any
	conflicts []*importLine
}

type uniqueTarget struct {
	line   *importLine
	except any // An update can keep its own value.
}

func (seen importSeen) collectUnique(batch []*importLine, matches [][]any, key binding) {
	for i, line := range batch {
		if line.Status != string(resource.Create) && line.Status != string(resource.Update) {
			continue
		}
		target := uniqueTarget{line: line}
		if existing := matches[i]; len(existing) == 1 {
			target.except = reflect.ValueOf(existing[0]).FieldByIndex(key.index).Interface()
		}
		for j := range seen.checks {
			check := &seen.checks[j]
			// Include server-derived values after BeforeSave, but no absent slug.
			if value, ok := line.uniqueValue(check.column); ok {
				check.add(value, target)
			}
		}
	}
}

// Bind native scalars, including named types with display methods. A hook
// may clear a field, so NULL must be distinct from empty text, false and zero.
func uniqueScalar(value reflect.Value) any {
	v := reflect.Indirect(value)
	switch v.Kind() {
	case reflect.Invalid:
		return nil
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return v.Bool()
	default:
		return v.Int()
	}
}

// File duplicates and stored matches must use the same value after BeforeSave.
// On updates the change set omits inputs that retained their original value.
func (line *importLine) uniqueValue(column *importColumn) (any, bool) {
	value, ok := line.postUpdate[column.field.Column]
	if !ok {
		value, ok = line.values[column.field.Column]
	}
	return uniqueScalar(reflect.ValueOf(value)), ok
}

func (c *uniqueCheck) add(key any, target uniqueTarget) {
	if c.pending == nil {
		c.pending = make(map[any][]uniqueTarget)
	}
	if key != nil && len(c.pending[key]) == 0 {
		c.values = append(c.values, key)
	}
	c.pending[key] = append(c.pending[key], target)
}

func (s *store[T]) importUniqueLookup(ctx context.Context, opts *ImportOptions[T], checks []uniqueCheck) error {
	q, err := s.importQuery(ctx)
	if err != nil {
		return err
	}
	if scope := opts.uniqueScope; scope != nil {
		q = q.WhereGroup(func(group *model.Builder[T]) *model.Builder[T] {
			if narrowed := scope(ctx, group); narrowed != nil {
				return narrowed
			}
			err = resource.ErrForbidden
			return group
		})
		if err != nil {
			return err
		}
	}
	for i := range checks {
		check := &checks[i]
		for values := range slices.Chunk(check.values, uniqueBatchSize) {
			if err := s.uniqueBatch(ctx, opts, q, check, values); err != nil {
				return err
			}
		}
		if len(check.pending[nil]) > 0 {
			if err := s.uniqueBatch(ctx, opts, q, check, []any{nil}); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (s *store[T]) uniqueBatch(
	ctx context.Context, opts *ImportOptions[T], q *model.Builder[T], check *uniqueCheck, values []any,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if resolve := opts.uniqueResolver; resolve != nil {
		ids, err := resolve(ctx, check.column.key, slices.Clone(values))
		if err != nil {
			return err
		}
		// A stale index can return a row whose current value belongs to a
		// different batch. Only compare the inputs of this resolver call.
		part := uniqueCheck{column: check.column, pending: make(map[any][]uniqueTarget, len(values))}
		for _, value := range values {
			part.pending[value] = check.pending[value]
		}
		for batch := range slices.Chunk(ids, uniqueBatchSize) {
			if err := s.resolvedUniqueRows(ctx, q, &part, values, batch); err != nil {
				return err
			}
		}
		check.conflicts = append(check.conflicts, part.conflicts...)
		return ctx.Err()
	}
	column := check.column.field.Column
	if values[0] == nil {
		q = q.WhereNull(column)
	} else {
		q = q.WhereIn(column, values)
	}
	// Legacy data may contain more than one owner of a value.
	for rows, err := range q.ChunkByIDDesc(ctx, uniqueBatchSize) {
		if err != nil {
			return err
		}
		if err := s.compareUniqueRows(ctx, check, values, rows); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *store[T]) resolvedUniqueRows(
	ctx context.Context, q *model.Builder[T], check *uniqueCheck, values []any, ids []string,
) error {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !s.validBatchID(id) {
			return ErrInvalidResolverID
		}
		wanted[id] = true
	}
	rows, err := s.rowsByID(ctx, q.WhereIn(s.key.field.Column, ids))
	if errors.Is(err, resource.ErrInvalidQuery) {
		return ErrInvalidResolverID
	}
	if err != nil {
		return err
	}
	for _, row := range rows {
		id, err := s.id(reflect.ValueOf(row))
		if err != nil {
			return err
		}
		if !wanted[id] {
			return ErrInvalidResolverID
		}
	}
	return s.compareUniqueRows(ctx, check, values, rows)
}

func (s *store[T]) compareUniqueRows(ctx context.Context, check *uniqueCheck, values []any, rows []T) error {
	if len(rows) == 0 {
		return ctx.Err()
	}
	// Resolve the schema once per page, while checking access to every
	// matching row even after the last pending conflict has been found.
	schema, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return err
	}
	page := make([]reflect.Value, len(rows))
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := &rows[i]
		if err := s.authorize(ctx, resource.List, row); err != nil {
			return err
		}
		fp, err := s.recordFieldPolicy(ctx, schema, *row)
		if err != nil {
			return err
		}
		if !fp.canRead(check.column.field) {
			return resource.ErrForbidden
		}
		page[i] = reflect.ValueOf(row).Elem()
	}
	return check.compare(ctx, &s.importer.drv, values, page)
}

func (m *modelImporter) finishImportChecks(ctx context.Context, seen importSeen, lines []*importLine) error {
	if len(lines) == 0 || len(seen.checks) == 0 {
		return nil
	}
	validation := m.cfg.observer.Validate()
	defer validation.Finish(0)
	if err := m.drv.uniqueLookup(ctx, seen.checks); err != nil {
		return err
	}
	// Stored conflicts precede file duplicates in declaration order, even
	// when different columns found their matches on different pages.
	for _, check := range slices.Backward(seen.checks) {
		for _, line := range check.conflicts {
			line.Status = importConflict
			line.problems = slices.Insert(line.problems, 0, importing.Problem{
				Number: line.Number, Field: check.column.key, Code: "unique_conflict", Message: "This value is already in use.",
			})
		}
	}
	return m.checkFileCollations(ctx, seen.unique)
}

func (c *uniqueCheck) match(value, id any) {
	targets := c.pending[value]
	if len(targets) == 0 {
		return
	}
	remaining := targets[:0]
	for _, target := range targets {
		if id != nil && target.except == id {
			remaining = append(remaining, target)
		} else {
			c.conflicts = append(c.conflicts, target.line)
		}
	}
	if len(remaining) == 0 {
		delete(c.pending, value)
	} else {
		c.pending[value] = remaining
	}
}

func (c *uniqueCheck) compare(ctx context.Context, drv *importDriver, values []any, page []reflect.Value) error {
	if len(c.pending) == 0 {
		return nil
	}
	var text []string
	var ids []any
	for _, row := range page {
		// A nil embedded parent yields an invalid field, which uniqueScalar
		// treats as NULL just like a nil scalar pointer.
		field, _ := row.FieldByIndexErr(c.column.index)
		value := uniqueScalar(field)
		id := row.FieldByIndex(drv.key.index).Interface()
		if str, ok := value.(string); ok {
			text = append(text, str)
			ids = append(ids, id)
		} else {
			c.match(value, id)
		}
	}
	if len(text) == 0 || len(c.pending) == 0 || values[0] == nil {
		return nil
	}
	input := make([]string, len(values))
	for i, v := range values {
		input[i] = reflect.ValueOf(v).String()
	}
	return c.compareText(ctx, drv, input, text, ids)
}

func (c *uniqueCheck) compareText(ctx context.Context, drv *importDriver, candidates, text []string, ids []any) error {
	// Only the database knows the text column's equality rules. Pass plain
	// strings from this page, never a second query over live model data.
	empty, args, err := drv.emptyCollation(ctx, c.column.field.Column)
	if err != nil {
		return err
	}
	input, err := textValueTable(ctx, empty, args)
	if err != nil {
		return err
	}
	fileLimit, pageLimit := uniqueBatchSize, uniqueBatchSize
	if input == "" {
		fileLimit, pageLimit = importBatchSize, importBatchSize
	}
	for values := range slices.Chunk(candidates, fileLimit) {
		start := 0
		for rows := range slices.Chunk(text, pageLimit) {
			groups, err := uniqueTextGroups(ctx, append(values, rows...), input, empty, args)
			if err != nil {
				return err
			}
			c.matchGroups(groups, values, ids[start:start+len(rows)])
			start += len(rows)
		}
	}
	return nil
}

// A group owned by several records conflicts even when one of them is
// the row being updated. The group index uses the column's collation.
func (c *uniqueCheck) matchGroups(groups []int, values []string, ids []any) {
	owners := make(map[int]any, len(ids))
	for i, group := range groups[len(values):] {
		if id, ok := owners[group]; ok && id != ids[i] {
			owners[group] = nil
		} else {
			owners[group] = ids[i]
		}
	}
	for i, group := range groups[:len(values)] {
		if owner, ok := owners[group]; ok {
			c.match(values[i], owner)
		}
	}
}

func uniqueTextGroups(ctx context.Context, values []string, input, empty string, args []any) ([]int, error) {
	source := empty
	if input != "" {
		payload, err := json.Marshal(values)
		if err != nil {
			return nil, err
		}
		args = append(args, string(payload))
		source += " UNION ALL " + input
	} else {
		// Retain bounded comparisons for drivers without a JSON table.
		source += strings.Repeat(" UNION ALL SELECT ?, ? + 0", len(values))
		for i, v := range values {
			args = append(args, v, i)
		}
	}
	query := "SELECT MIN(input_index) OVER (PARTITION BY file_value) FROM (" + source + ") AS compared ORDER BY input_index"
	groups, err := db.Select[int](ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(groups) != len(values) {
		return nil, importing.ErrStale
	}
	return groups, nil
}
