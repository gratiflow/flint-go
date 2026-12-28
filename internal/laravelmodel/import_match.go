package laravelmodel

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"go.laravel.com/model"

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
