package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"reflect"
	"slices"
	"strconv"
	"strings"

	excel "github.com/assurrussa/laravel-go-excel"
	"github.com/assurrussa/laravel-go-excel/laravel"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

// ErrExportLimit indicates that the result cannot fit a synchronous export.
var ErrExportLimit = errors.New("flint: export limit exceeded")

// ExportSelection narrows an authorized list. Nil slices keep the complete
// list and declared field order. Explicit empty selections are invalid.
type ExportSelection struct {
	RecordIDs []string
	Fields    []string
	// Observe receives each accepted row, including its key even when hidden
	// from the file. It runs inside the cursor and must never issue SQL.
	Observe func(id string, row excel.Row)
}

// exportProjection belongs to one cursor. Its columns may reference the
// immutable registration, and its remaining IDs are consumed as rows arrive.
type exportProjection struct {
	keys      []string
	columns   []binding
	remaining map[string]bool
	observe   func(string, excel.Row)
	schemaFP  resolvedFieldPolicy
}

type exportEngine interface {
	CanQueueExport() bool
	ExportFormats() []excel.Format
	ExportFields() []string
	ExportFieldsFor(ctx context.Context) ([]string, error)
	ExportMaxSelected() int
	ExportLimits() (int, int64)
	AuthorizeExport(ctx context.Context) (string, error)
	ValidateExport(ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string) error
	Export(
		ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string, dst io.Writer, limit int,
	) (int, error)
}

type exportConfig struct {
	keys         []string
	formats      []excel.Format
	policy       func(context.Context) error
	resolveScope func(context.Context) (string, error)
	columns      []binding
	maxRows      int
	maxBytes     int64
	limitsSet    bool
	queue        bool
}

// ExportOptions declares the allowed projection for one resource's list operation.
type ExportOptions[T any] struct {
	cfg  exportConfig
	bind func(*store[T]) (exportEngine, error)
}

// Export opts in to downloading a model-backed collection.
func Export[T any]() *ExportOptions[T] {
	return &ExportOptions[T]{bind: bindModelExporter[T]}
}

// Fields declares the readable list fields in file order.
func (o *ExportOptions[T]) Fields(keys ...string) *ExportOptions[T] {
	o.cfg.keys = slices.Clone(keys)
	return o
}

// Formats declares the downloads available for this resource.
func (o *ExportOptions[T]) Formats(formats ...excel.Format) *ExportOptions[T] {
	o.cfg.formats = slices.Clone(formats)
	return o
}

// AllowQueue enables background exports when the panel installs BackgroundOperations.
// The host's policies and scope must also work outside a browser request.
func (o *ExportOptions[T]) AllowQueue() *ExportOptions[T] {
	o.cfg.queue = true
	return o
}

// Authorize adds a host policy. This policy is required when Access is absent.
func (o *ExportOptions[T]) Authorize(policy func(context.Context) error) *ExportOptions[T] {
	o.cfg.policy = policy
	return o
}

// Scope selects one trusted kind/id partition for a resource using AccessScopes.
// The partition must be available before the query, even for an empty result.
// AccessScopes must resolve each row in memory while its cursor is open.
func (o *ExportOptions[T]) Scope(resolve func(context.Context) (string, error)) *ExportOptions[T] {
	o.cfg.resolveScope = resolve
	return o
}

// Limits sets the maximum number of data rows and file bytes. Both must be positive.
func (o *ExportOptions[T]) Limits(rows int, bytes int64) *ExportOptions[T] {
	o.cfg.maxRows, o.cfg.maxBytes, o.cfg.limitsSet = rows, bytes, true
	return o
}

func (s *store[T]) bindExport() error {
	if s.options.Export == nil {
		return nil
	}
	if s.options.Export.bind == nil {
		return errors.New("export options must be created with operations.Export")
	}
	exporter, err := s.options.Export.bind(s)
	if err != nil {
		return err
	}
	s.exporter = exporter
	return nil
}

func (s *store[T]) CanQueueExport() bool {
	return s.exporter != nil && s.exporter.CanQueueExport()
}

func (s *store[T]) ExportFormats() []excel.Format {
	if s.exporter == nil {
		return nil
	}
	return s.exporter.ExportFormats()
}

func (s *store[T]) ExportFields() []string {
	if s.exporter == nil {
		return nil
	}
	return s.exporter.ExportFields()
}

// ExportFieldsFor returns the readable export columns available to the caller.
func (s *store[T]) ExportFieldsFor(ctx context.Context) ([]string, error) {
	if s.exporter == nil {
		return nil, nil
	}
	return s.exporter.ExportFieldsFor(ctx)
}

func (s *store[T]) ExportMaxSelected() int {
	if s.exporter == nil {
		return 0
	}
	return s.exporter.ExportMaxSelected()
}

func (s *store[T]) ExportLimits() (int, int64) {
	if s.exporter == nil {
		return 0, 0
	}
	return s.exporter.ExportLimits()
}

// AuthorizeExport checks List and Export against the same operation decision.
// A grant in another partition cannot authorize this download.
func (s *store[T]) AuthorizeExport(ctx context.Context) (string, error) {
	if s.exporter == nil {
		return "", resource.ErrForbidden
	}
	return s.exporter.AuthorizeExport(ctx)
}

// ValidateExport prepares the same authorized query as Export without opening a cursor.
func (s *store[T]) ValidateExport(
	ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string,
) error {
	if s.exporter == nil {
		return resource.ErrInvalidQuery
	}
	return s.exporter.ValidateExport(ctx, q, selection, format, scope)
}

// Export consumes the trusted scope returned by AuthorizeExport in this operation.
// A nil destination scans the same rows for verification without encoding a file.
// Output is provisional until the entire write succeeds.
func (s *store[T]) Export(
	ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string, dst io.Writer, limit int,
) (int, error) {
	if s.exporter == nil {
		return 0, resource.ErrInvalidQuery
	}
	return s.exporter.Export(ctx, q, selection, format, scope, dst, limit)
}

func (c *exportConfig) compile(fields []binding, hasAccessScopes bool) error {
	if len(c.keys) == 0 || len(c.formats) == 0 {
		return errors.New("export requires fields and formats")
	}
	if (c.resolveScope != nil) != hasAccessScopes {
		return errors.New("export scope must be declared together with the resource scope adapters")
	}
	if !c.limitsSet {
		c.maxRows, c.maxBytes = 100_000, 32<<20
	}
	if c.maxRows <= 0 || c.maxBytes <= 0 {
		return errors.New("export limits must be positive")
	}
	for i, format := range c.formats {
		if format != excel.CSV && format != excel.XLSX || slices.Contains(c.formats[:i], format) {
			return fmt.Errorf("unsupported or duplicate export format %q", format)
		}
	}
	c.columns = make([]binding, len(c.keys))
	for i, key := range c.keys {
		n := slices.IndexFunc(fields, func(b binding) bool { return b.field.Key == key })
		if n < 0 || slices.Contains(c.keys[:i], key) {
			return fmt.Errorf("unknown or duplicate export field %q", key)
		}
		b := fields[n]
		if b.aggregate || !b.readablePrimitive() || b.field.HideOnIndex || b.field.Kind == resource.MultiSelect {
			return fmt.Errorf("unsupported export field %q", key)
		}
		c.columns[i] = b
	}
	c.keys = slices.Clone(c.keys)
	c.formats = slices.Clone(c.formats)
	return nil
}

func (c *exportConfig) columnsFor(fp resolvedFieldPolicy) ([]string, []binding) {
	if !fp.restricted {
		return c.keys, c.columns
	}
	keys := make([]string, 0, len(c.keys))
	cols := make([]binding, 0, len(c.columns))
	for i, b := range c.columns {
		if fp.canRead(b.field) {
			keys = append(keys, c.keys[i])
			cols = append(cols, b)
		}
	}
	return keys, cols
}

func (c *exportConfig) maxSelected() int {
	return min(500, c.maxRows)
}

func (c *exportConfig) projectionFor(
	selection ExportSelection, fp resolvedFieldPolicy, validBatchID func(string) bool,
) (exportProjection, error) {
	allowedKeys, allowedCols := c.columnsFor(fp)
	if len(allowedKeys) == 0 {
		return exportProjection{}, resource.ErrForbidden
	}
	p := exportProjection{keys: allowedKeys, columns: allowedCols, observe: selection.Observe, schemaFP: fp}
	if keys := selection.Fields; keys != nil {
		if len(keys) == 0 || len(keys) > len(allowedKeys) {
			return exportProjection{}, resource.ErrInvalidQuery
		}
		p.keys = slices.Clone(keys)
		p.columns = make([]binding, len(keys))
		for i, key := range keys {
			n := slices.Index(allowedKeys, key)
			if n < 0 || slices.Contains(keys[:i], key) {
				return exportProjection{}, resource.ErrInvalidQuery
			}
			p.columns[i] = allowedCols[n]
		}
	}
	ids := selection.RecordIDs
	if ids == nil {
		return p, nil
	}
	if len(ids) == 0 {
		return exportProjection{}, resource.ErrInvalidQuery
	}
	if len(ids) > c.maxSelected() {
		return exportProjection{}, ErrExportLimit
	}
	p.remaining = make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validBatchID(id) || p.remaining[id] {
			return exportProjection{}, resource.ErrInvalidQuery
		}
		p.remaining[id] = true
	}
	return p, nil
}

func exportScope(scope string) (rbac.ScopeRef, error) {
	kind, id, ok := strings.Cut(scope, "/")
	ref := rbac.ScopeRef{Kind: kind, ID: id}
	if !ok || ref.Global() || !ref.Valid() {
		return rbac.ScopeRef{}, resource.ErrForbidden
	}
	return ref, nil
}

func exportCellsFor(
	key binding, resourceKey string, value reflect.Value, columns []binding, fp resolvedFieldPolicy,
) (excel.Row, error) {
	cells := make(excel.Row, len(columns))
	for i, b := range columns {
		if !fp.canRead(b.field) {
			continue
		}
		if b.field.Column != "" && b.field.Column == key.field.Column {
			id, err := recordID(key, resourceKey, value)
			if err != nil {
				return nil, err
			}
			cells[i] = id
			continue
		}
		field, err := value.FieldByIndexErr(b.index)
		if err != nil {
			continue // A nil embedded pointer has no value.
		}
		field = reflect.Indirect(field)
		if !field.IsValid() {
			continue
		}
		switch b.field.Kind {
		case resource.Date, resource.DateTime, resource.Decimal:
			if v, ok := b.publicExtraValue(field); ok {
				cells[i] = v
			}
			continue
		}
		switch field.Kind() {
		case reflect.String:
			cells[i] = field.String()
		case reflect.Bool:
			cells[i] = field.Bool()
		case reflect.Float32, reflect.Float64:
			cells[i] = strconv.FormatFloat(field.Float(), 'f', -1, field.Type().Bits())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			cells[i] = field.Uint()
		default:
			cells[i] = field.Int() // compileField permits only signed integer scalars here.
		}
	}
	return cells, nil
}

func matchingExportRows(rows iter.Seq2[excel.Row, error]) iter.Seq2[excel.Row, error] {
	return func(yield func(excel.Row, error) bool) {
		for row, err := range rows {
			if len(row) == 0 && err == nil {
				continue
			}
			if !yield(row, err) {
				return
			}
		}
	}
}

type modelExporter[T any] struct {
	s   *store[T]
	cfg exportConfig
}

func bindModelExporter[T any](s *store[T]) (exportEngine, error) {
	cfg := s.options.Export.cfg
	if err := cfg.compile(s.fields, s.options.AccessScopes != nil); err != nil {
		return nil, err
	}
	return &modelExporter[T]{s: s, cfg: cfg}, nil
}

func (e *modelExporter[T]) CanQueueExport() bool          { return e.cfg.queue }
func (e *modelExporter[T]) ExportFormats() []excel.Format { return slices.Clone(e.cfg.formats) }
func (e *modelExporter[T]) ExportFields() []string        { return slices.Clone(e.cfg.keys) }
func (e *modelExporter[T]) ExportMaxSelected() int        { return e.cfg.maxSelected() }
func (e *modelExporter[T]) ExportLimits() (int, int64)    { return e.cfg.maxRows, e.cfg.maxBytes }

func (e *modelExporter[T]) ExportFieldsFor(ctx context.Context) ([]string, error) {
	fp, err := e.s.schemaFieldPolicy(ctx)
	if err != nil {
		return nil, err
	}
	keys, _ := e.cfg.columnsFor(fp)
	return slices.Clone(keys), nil
}

func (e *modelExporter[T]) AuthorizeExport(ctx context.Context) (string, error) {
	if !accesscheck.AllowsMutation(ctx) {
		return "", resource.ErrForbidden
	}
	if err := e.s.Authorize(ctx, resource.List); err != nil {
		return "", err
	}
	var (
		scope string
		refs  []rbac.ScopeRef
	)
	if e.cfg.resolveScope != nil {
		resolved, err := e.cfg.resolveScope(ctx)
		if err != nil {
			return "", err
		}
		ref, err := exportScope(resolved)
		if err != nil {
			return "", err
		}
		scope, refs = resolved, []rbac.ScopeRef{ref}
	}
	if decision := accesscheck.From(ctx); decision != nil {
		for _, op := range []resource.Operation{resource.List, resource.Export} {
			if err := decision.Check(ctx, e.s.permissionKey(op), refs...); err != nil {
				return scope, err
			}
		}
	} else if e.cfg.policy == nil {
		return scope, resource.ErrForbidden
	}
	if err := e.s.options.Authorize(ctx, resource.Export, nil); err != nil {
		return scope, err
	}
	if e.cfg.policy != nil {
		if err := e.cfg.policy(ctx); err != nil {
			return scope, err
		}
	}
	fp, err := e.s.schemaFieldPolicy(ctx)
	if err != nil {
		return scope, err
	}
	if keys, _ := e.cfg.columnsFor(fp); len(keys) == 0 {
		return scope, resource.ErrForbidden
	}
	return scope, nil
}

func (e *modelExporter[T]) ValidateExport(
	ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string,
) error {
	_, _, err := e.prepareExport(ctx, q, selection, format, scope)
	return err
}

func (e *modelExporter[T]) prepareExport(
	ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string,
) (*model.Builder[T], exportProjection, error) {
	if !slices.Contains(e.cfg.formats, format) {
		return nil, exportProjection{}, resource.ErrInvalidQuery
	}
	fp, err := e.s.schemaFieldPolicy(ctx)
	if err != nil {
		return nil, exportProjection{}, err
	}
	projection, err := e.cfg.projectionFor(selection, fp, e.s.validBatchID)
	if err != nil {
		return nil, exportProjection{}, err
	}
	builder, err := e.s.orderedFor(q.Sort, projection.schemaFP, func() (*model.Builder[T], error) {
		return e.exportQueryFor(ctx, q.Filters, scope, projection.schemaFP)
	})
	if err != nil {
		return nil, exportProjection{}, err
	}
	if selection.RecordIDs != nil {
		builder = builder.WhereIn(e.s.key.field.Column, selection.RecordIDs)
	}
	return builder, projection, nil
}

func (e *modelExporter[T]) Export(
	ctx context.Context, q resource.Query, selection ExportSelection, format excel.Format, scope string, dst io.Writer, limit int,
) (int, error) {
	maxRows, _ := e.ExportLimits()
	if limit <= 0 || limit > maxRows || (dst == nil && selection.Observe == nil) {
		return 0, resource.ErrInvalidQuery
	}
	builder, projection, err := e.prepareExport(ctx, q, selection, format, scope)
	if err != nil {
		return 0, err
	}
	if e.s.options.AccessScopes == nil && selection.RecordIDs == nil {
		return e.writeExport(ctx, builder, projection, format, scope, dst, limit)
	}
	// Scope may pin a tenant connection with On. Bind both the cursor and
	// AccessScopes to its transaction so nested SQL fails with db.ErrCursorOpen
	// instead of waiting for another connection from an exhausted pool.
	conn, err := e.s.scopeConnection(ctx, builder)
	if err != nil {
		return 0, err
	}
	conn = conn.Within(ctx)
	write := func(tx context.Context) (int, error) {
		return e.writeExport(tx, builder.On(db.From(tx)), projection, format, scope, dst, limit)
	}
	// PostgreSQL may reject a route-safe UUID or a Go integer wider than
	// its SQL column. Isolate invalid parameters from the caller's transaction.
	checkIDs := selection.RecordIDs != nil && conn.Dialect() == db.Postgres
	if !checkIDs && (conn.InTransaction() || e.s.options.AccessScopes == nil) {
		return write(conn.Context(ctx))
	}
	n, err := db.TransactionValue(conn.Context(ctx), write)
	if checkIDs && db.FailureOf(err) == db.InvalidValue {
		return 0, resource.ErrInvalidQuery
	}
	return n, err
}

func (e *modelExporter[T]) writeExport(
	ctx context.Context, builder *model.Builder[T], p exportProjection, format excel.Format, scope string, dst io.Writer, limit int,
) (int, error) {
	count := 0
	rows := laravel.Rows(ctx, builder, func(row T) (excel.Row, error) {
		if count >= limit {
			return nil, ErrExportLimit
		}
		record, err := e.exportRow(ctx, row, scope, p)
		if len(record) > 0 {
			count++
		}
		return record, err
	})
	if dst == nil {
		for _, err := range rows {
			if err != nil {
				return 0, err
			}
		}
		return count, ctx.Err()
	}
	if p.remaining != nil {
		// Peek once on the same cursor. An empty explicit selection has no
		// file, even if the headers alone would exceed the byte budget.
		next, stop := iter.Pull2(matchingExportRows(rows))
		defer stop()
		row, err, ok := next()
		if !ok || err != nil {
			return 0, err
		}
		rows = func(yield func(excel.Row, error) bool) {
			for ok && yield(row, err) {
				row, err, ok = next()
			}
		}
	}
	if err := excel.Write(ctx, dst, format, p.keys, rows); err != nil {
		if errors.Is(err, excel.ErrLimit) {
			return 0, ErrExportLimit
		}
		return 0, err
	}
	return count, nil
}

func (e *modelExporter[T]) exportQueryFor(
	ctx context.Context, filters map[string]string, scope string, fp resolvedFieldPolicy,
) (*model.Builder[T], error) {
	filtered, trashedMode, err := e.s.trashFilter(filters)
	if err != nil {
		return nil, err
	}
	query, err := e.s.listQueryForMode(ctx, filtered, trashedMode, fp)
	if err != nil {
		return nil, err
	}
	if e.s.options.AccessScopeQuery == nil {
		if scope != "" {
			return nil, resource.ErrForbidden
		}
		return query, nil
	}
	ref, err := exportScope(scope)
	if err != nil {
		return nil, err
	}
	// listQuery already restricts rows to the list policy. Intersect that SQL
	// predicate with the one partition approved for the export.
	predicate, err := e.s.accessScopePredicate(ctx, []rbac.ScopeRef{ref})
	if err != nil {
		return nil, err
	}
	if predicate == nil {
		return nil, resource.ErrForbidden
	}
	return query.WhereExists(predicate), nil
}

func (e *modelExporter[T]) exportRow(ctx context.Context, row T, scope string, p exportProjection) (excel.Row, error) {
	if e.s.options.AccessScopes != nil {
		actual, err := e.s.exactScope(ctx, row)
		if err != nil {
			return nil, err
		}
		if actual != scope {
			return nil, resource.ErrForbidden
		}
	}
	rowFP, err := e.s.recordFieldPolicy(ctx, p.schemaFP, row)
	if err != nil {
		return nil, err
	}
	value := reflect.ValueOf(row)
	var id string
	if p.remaining != nil || p.observe != nil {
		id, err = e.s.id(value)
		if err != nil {
			return nil, err
		}
	}
	if p.remaining != nil {
		if !p.remaining[id] {
			// The SQL collation may equate different keys. A zero-width
			// projection is never a data row, even without an ID column.
			return excel.Row{}, nil
		}
		delete(p.remaining, id)
	}
	cells, err := exportCellsFor(e.s.key, e.s.descriptor.Key, value, p.columns, rowFP)
	if err == nil && p.observe != nil {
		p.observe(id, cells)
	}
	return cells, err
}
