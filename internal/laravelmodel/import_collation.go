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
	// The empty arm supplies only the column's comparison rules. No stored
	// record can enter this query. The file is supplied as one bound value.
	empty, args, err := emptySelect(ctx, column)
	if err != nil {
		return nil, err
	}
	input, err := textValueTable(ctx, empty, args)
	if err != nil || input == "" {
		return nil, err // Exact duplicates have already been checked.
	}
	payload, err := json.Marshal(values)
	if err != nil {
		return nil, err
	}
	query := `SELECT input_index FROM (
		SELECT input_index, COUNT(*) OVER (PARTITION BY file_value) AS occurrences
		FROM (` + empty + " UNION ALL " + input + `) AS file_values
	) AS counted WHERE occurrences > 1`
	return db.Select[int](ctx, query, append(args, string(payload))...)
}

func textValueTable(ctx context.Context, empty string, args []any) (string, error) {
	switch db.From(ctx).Dialect() {
	case db.SQLite:
		return "SELECT value, key FROM json_each(?)", nil
	case db.Postgres:
		return postgresTextValueTable(ctx, empty, args)
	case db.MySQL, db.MariaDB:
		// JSON_UNQUOTE lets the column's collation take precedence over
		// the connection default, including for case-sensitive columns.
		return `SELECT JSON_UNQUOTE(item), pos - 1
			FROM JSON_TABLE(?, '$[*]' COLUMNS(item JSON PATH '$', pos FOR ORDINALITY)) AS src`, nil
	default:
		return "", nil
	}
}

// PostgreSQL resolves citext UNION ALL text as text. Match the input type
// only for the extension's citext, leaving the column arm to supply its
// collation. The scalar subquery has the column type even on an empty table.
func postgresTextValueTable(ctx context.Context, empty string, args []any) (string, error) {
	query := `SELECT pg_catalog.quote_ident(n.nspname)
		FROM pg_catalog.pg_type AS t
		JOIN pg_catalog.pg_namespace AS n ON n.oid = t.typnamespace
		JOIN pg_catalog.pg_extension AS e ON e.extnamespace = n.oid
		WHERE e.extname = 'citext' AND t.typname = 'citext'
		  AND t.oid = pg_catalog.pg_typeof((SELECT file_value FROM (` + empty + `) AS target))`
	schemas, err := db.Select[string](ctx, query, args...)
	if err != nil {
		return "", err
	}
	value := "value"
	if len(schemas) != 0 {
		value += "::" + schemas[0] + ".citext"
	}
	return "SELECT " + value + ", pos - 1 FROM json_array_elements_text(?::json) WITH ORDINALITY AS src(value, pos)", nil
}
