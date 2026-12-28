package laravelmodel

import (
	"context"
	"encoding/json/v2"
	"maps"
	"reflect"
	"slices"

	"go.laravel.com/db"
)

const duplicateValueMessage = "The file repeats this unique value."

// Values that differ byte-for-byte may compare equal on the target column.
// Compare each distinct spelling once across the entire file. Keep spellings
// already reported as duplicates so they can still collide with a third row.
func (m *modelImporter) checkFileCollations(ctx context.Context, seen map[string]importValues) error {
	return m.cfg.checkFileCollations(ctx, seen, m.drv.emptyCollation)
}

func (o *importConfig) checkFileCollations(
	ctx context.Context,
	seen map[string]importValues,
	emptySelect func(ctx context.Context, column string) (string, []any, error),
) error {
	for _, key := range o.unique {
		c := o.columns[key]
		if len(seen[key]) < 2 || c.scalarType().Kind() != reflect.String {
			continue
		}
		values := slices.Collect(maps.Keys(seen[key]))
		duplicates, err := duplicateTextIndexes(ctx, emptySelect, c.field.Column, values)
		if err != nil {
			return err
		}
		for _, index := range duplicates {
			if line := seen[key][values[index]]; line != nil {
				line.conflict(key, "duplicate_value", duplicateValueMessage)
			}
		}
	}
	return nil
}

func duplicateTextIndexes(
	ctx context.Context,
	emptySelect func(ctx context.Context, column string) (string, []any, error),
	column string,
	values []string,
) ([]int, error) {
	input := textValueTable(ctx)
	if input == "" {
		return nil, nil // Exact duplicates have already been checked.
	}

	payload, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	// The empty arm supplies only the column's comparison rules. No stored
	// record can enter this query. The file is supplied as one bound value.
	empty, args, err := emptySelect(ctx, column)
	if err != nil {
		return nil, err
	}
	query := `SELECT input_index FROM (
		SELECT input_index, COUNT(*) OVER (PARTITION BY file_value) AS occurrences
		FROM (` + empty + " UNION ALL " + input + `) AS file_values
	) AS counted WHERE occurrences > 1`
	return db.Select[int](ctx, query, append(args, string(payload))...)
}

func textValueTable(ctx context.Context) string {
	switch db.From(ctx).Dialect() {
	case db.SQLite:
		return "SELECT value, key FROM json_each(?)"
	case db.Postgres:
		return "SELECT value, pos - 1 FROM json_array_elements_text(?::json) WITH ORDINALITY AS src(value, pos)"
	case db.MySQL:
		// JSON_UNQUOTE lets the column's collation take precedence over
		// the connection default, including for case-sensitive columns.
		return `SELECT JSON_UNQUOTE(item), pos - 1
			FROM JSON_TABLE(?, '$[*]' COLUMNS(item JSON PATH '$', pos FOR ORDINALITY)) AS src`
	default:
		return ""
	}
}
