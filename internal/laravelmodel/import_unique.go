package laravelmodel

import (
	"context"
	"encoding/json/v2"
	"maps"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/resource"
)

// Input decoding, model reads and collation comparisons have independent limits.
// Neither the models nor their permissions survive a page.
const uniquePageSize = 512

type uniqueCheck struct {
	column    *importColumn
	pending   map[string][]uniqueTarget
	nulls     []uniqueTarget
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
			if value, ok := line.values[check.column.field.Column]; ok {
				check.add(value, target)
			}
		}
	}
}

func (c *uniqueCheck) add(value any, target uniqueTarget) {
	v := reflect.Indirect(reflect.ValueOf(value))
	if !v.IsValid() {
		// A hook can clear a nullable field. NULL is its own comparison
		// group, distinct from an empty string, false or zero.
		c.nulls = append(c.nulls, target)
		return
	}
	if c.pending == nil {
		c.pending = make(map[string][]uniqueTarget)
	}
	key := importScalar(v)
	c.pending[key] = append(c.pending[key], target)
}

// A conflict reveals equality even when the response omits the other record.
// Always check every row in the scope, even with no valid inputs or after
// finding all conflicts. Only compare values from the authorized models.
func (s *store[T]) importUniquePages(ctx context.Context, visit func([]reflect.Value) error) error {
	q, err := s.importQuery(ctx)
	if err != nil {
		return err
	}
	for rows, err := range q.ChunkByIDDesc(ctx, uniquePageSize) {
		if err != nil {
			return err
		}
		var page []reflect.Value
		if visit != nil {
			page = make([]reflect.Value, len(rows))
		}
		for i := range rows {
			if err := s.authorizeUniqueRow(ctx, &rows[i]); err != nil {
				return err
			}
			if visit != nil {
				page[i] = reflect.ValueOf(&rows[i]).Elem()
			}
		}
		if visit != nil {
			if err := visit(page); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func (s *store[T]) authorizeUniqueRow(ctx context.Context, row *T) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.authorize(ctx, resource.List, row); err != nil {
		return err
	}
	fp, err := s.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return err
	}
	cfg := &s.importer.cfg
	for _, key := range cfg.unique {
		if !fp.canRead(cfg.columns[key].field) {
			return resource.ErrForbidden
		}
	}
	return nil
}

func (m *modelImporter) finishImportChecks(ctx context.Context, seen importSeen, lines []*importLine) error {
	if len(lines) == 0 || len(seen.checks) == 0 {
		return nil
	}
	validation := m.cfg.observer.Validate()
	defer validation.Finish(0)
	err := m.drv.uniquePages(ctx, func(page []reflect.Value) error {
		for i := range seen.checks {
			if err := seen.checks[i].compare(ctx, &m.drv, page); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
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

func (c *uniqueCheck) match(value string, id any) {
	if targets := c.pending[value]; len(targets) != 0 {
		if others := c.unmatched(targets, id); len(others) != 0 {
			c.pending[value] = others
		} else {
			delete(c.pending, value)
		}
	}
}

func (c *uniqueCheck) unmatched(targets []uniqueTarget, id any) []uniqueTarget {
	remaining := targets[:0]
	for _, target := range targets {
		if id != nil && target.except == id {
			remaining = append(remaining, target)
		} else {
			c.conflicts = append(c.conflicts, target.line)
		}
	}
	return remaining
}

func (c *uniqueCheck) compare(ctx context.Context, drv *importDriver, page []reflect.Value) error {
	if len(c.pending) == 0 && len(c.nulls) == 0 {
		return nil
	}
	var text []string
	var ids []any
	for _, row := range page {
		v := reflect.Indirect(row.FieldByIndex(c.column.index))
		id := row.FieldByIndex(drv.key.index).Interface()
		switch {
		case !v.IsValid():
			c.nulls = c.unmatched(c.nulls, id)
		case v.Kind() == reflect.String:
			text = append(text, v.String())
			ids = append(ids, id)
		default:
			c.match(importScalar(v), id)
		}
	}
	if len(text) == 0 || len(c.pending) == 0 {
		return nil
	}
	return c.compareText(ctx, drv, text, ids)
}

func (c *uniqueCheck) compareText(ctx context.Context, drv *importDriver, text []string, ids []any) error {
	// Only the database knows the text column's equality rules. Pass plain
	// strings from this page, never a second query over live model data.
	input := textValueTable(ctx)
	fileLimit, pageLimit := importQueryLimit, uniquePageSize
	if input == "" {
		fileLimit, pageLimit = importBatchSize, importBatchSize
	}
	empty, args, err := drv.emptyCollation(ctx, c.column.field.Column)
	if err != nil {
		return err
	}
	for values := range slices.Chunk(slices.Collect(maps.Keys(c.pending)), fileLimit) {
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
