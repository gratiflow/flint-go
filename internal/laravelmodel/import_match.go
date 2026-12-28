package laravelmodel

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/resource"
)

// MatchField projections live in line.keys and never appear in the proposed
// update. Check their visibility on each match, lock and receipt lookup.
func (s *store[T]) checkImportMatchFields(ctx context.Context, row *T) error {
	fp, err := s.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return err
	}
	for _, key := range s.importer.cfg.match {
		if !fp.canRead(s.importer.cfg.columns[key].field) {
			return resource.ErrForbidden
		}
	}
	return nil
}

func importValue(row reflect.Value, b binding) string {
	if b.projection != nil {
		return b.projection.text(row)
	}
	v, err := row.FieldByIndexErr(b.index)
	if err != nil {
		return ""
	}
	return importScalar(v)
}

// A named scalar's String method may redact or format its value for display.
// Match using the primitive value on both sides of the lookup.
func importScalar(v reflect.Value) string {
	v = reflect.Indirect(v)
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	default:
		return ""
	}
}

// Check the original spelling too. A legacy SKU may include spaces, and
// matching both spellings must produce a conflict rather than pick a row.
func matchProjection[T any](q *model.Builder[T], p *relationProjection, raw, trimmed string) *model.Builder[T] {
	if raw == trimmed {
		return q.WhereRelationEq(p.name, p.column, trimmed)
	}
	return q.WhereGroup(func(group *model.Builder[T]) *model.Builder[T] {
		return group.WhereRelationEq(p.name, p.column, trimmed).OrWhereRelationEq(p.name, p.column, raw)
	})
}

func (o *importConfig) matchIndices(rv reflect.Value, wanted map[string][]int, batch []*importLine) []int {
	// Verify equality after SQL, including for case-insensitive collations.
	values := make(map[string]string, len(o.match))
	var padded map[string]string
	for _, key := range o.match {
		c := o.columns[key]
		v := importValue(rv, c.binding)
		if c.projection != nil && strings.TrimSpace(v) != v {
			if padded == nil {
				padded = make(map[string]string)
			}
			padded[key] = v
			v = strings.TrimSpace(v)
		}
		values[key] = v
	}
	candidates := wanted[importKey(o.match, values)]
	if len(padded) == 0 {
		return candidates
	}
	out := make([]int, 0, len(candidates))
	for _, i := range candidates {
		if sameSpelling(batch[i].Values, padded) {
			out = append(out, i)
		}
	}
	return out
}

func sameSpelling(input, padded map[string]string) bool {
	for key, value := range padded {
		if input[key] != value {
			return false
		}
	}
	return true
}

// A conflict reveals equality even if it omits the other row. Take the
// values and their access decisions from the same page, regardless of which
// inputs matched. Never query live values again after authorizing a row.
func (s *store[T]) importUniquePages(ctx context.Context, col *importColumn, visit func([]uniqueValue) error) error {
	q, err := s.importQuery(ctx)
	if err != nil {
		return err
	}
	for rows, err := range q.ChunkByIDDesc(ctx, importBatchSize) {
		if err != nil {
			return err
		}
		page := make([]uniqueValue, 0, len(rows))
		for i := range rows {
			row := &rows[i]
			if err := s.authorize(ctx, resource.List, row); err != nil {
				return err
			}
			fp, err := s.effectiveFieldPolicy(ctx, row)
			if err != nil {
				return err
			}
			if !fp.canRead(col.field) {
				return resource.ErrForbidden
			}
			v := reflect.ValueOf(*row)
			page = append(page, uniqueValue{id: v.FieldByIndex(s.key.index).Interface(), value: v.FieldByIndex(col.index).Interface()})
		}
		if visit != nil {
			if err := visit(page); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

type uniqueValue struct {
	id, value any
}

// Check every unique column, even if all proposed rows were rejected. A
// hidden match must not produce a different response from an absent one.
func (m *modelImporter) checkImportUnique(ctx context.Context, batch []*importLine, matches [][]any) error {
	var candidates []int
	for i, line := range batch {
		if line.Status == string(resource.Create) || line.Status == string(resource.Update) {
			candidates = append(candidates, i)
		}
	}
	for _, key := range m.cfg.unique {
		c := m.cfg.columns[key]
		pending := make(map[int]uniqueValue, len(candidates))
		for _, i := range candidates {
			val, ok := batch[i].values[c.field.Column]
			if !ok {
				continue // A derived slug is only assigned on creation.
			}
			var id any
			if existing := matches[i]; len(existing) == 1 {
				id = reflect.ValueOf(existing[0]).FieldByIndex(m.drv.key.index).Interface()
			}
			pending[i] = uniqueValue{id: id, value: val}
		}
		if err := m.drv.uniquePages(ctx, c, func(page []uniqueValue) error {
			return m.markImportConflicts(ctx, key, pending, page, batch)
		}); err != nil {
			return err
		}
	}
	return nil
}

// The empty arm supplies the column's type and collation. Only the input
// batch and the authorized page enter the window, at most 128 values.
func (m *modelImporter) markImportConflicts(
	ctx context.Context, key string, pending map[int]uniqueValue, page []uniqueValue, batch []*importLine,
) error {
	if len(pending) == 0 || len(page) == 0 {
		return nil
	}
	empty, args, err := m.drv.emptyCollation(ctx, m.cfg.columns[key].field.Column)
	if err != nil {
		return err
	}
	indexes := make([]int, 0, len(pending))
	for i, v := range pending {
		indexes = append(indexes, i)
		args = append(args, v.value, len(indexes))
	}
	for i, v := range page {
		args = append(args, v.value, len(indexes)+i+1)
	}
	n := len(indexes) + len(page)
	query := "SELECT MIN(input_index) OVER (PARTITION BY file_value) FROM (" + empty +
		strings.Repeat(" UNION ALL SELECT ?, ? + 0", n) + ") AS compared ORDER BY input_index"
	groups, err := db.Select[int](ctx, query, args...)
	if err != nil {
		return err
	}
	if len(groups) != n {
		return importing.ErrStale
	}
	for pos, i := range indexes {
		for j, value := range page {
			if groups[pos] == groups[len(indexes)+j] && !reflect.DeepEqual(pending[i].id, value.id) {
				batch[i].conflict(key, "unique_conflict", "This value is already in use.")
				delete(pending, i)
				break
			}
		}
	}
	return nil
}
