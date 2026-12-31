package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	excel "github.com/assurrussa/laravel-go-excel"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/recordupdate"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/telemetry"
)

type (
	importAlias      struct{ key, projection string }
	importResolution struct{ key, target, column string }
	importLength     struct {
		key   string
		chars int
	}
	importLookup func(context.Context, []string, bool) (map[string]string, error)
)

type importColumn struct {
	key string
	binding
	target       Compiled
	resolve      importLookup
	maxChars     int
	createMatch  *binding
	decimalMoney bool
}

type importConfig struct {
	observer              telemetry.ImportObserver
	derivedSlugs          []slugPlan
	planFields            []string
	fields, match, unique []string
	decimalMoney          []string
	aliases               []importAlias
	relations             []importResolution
	lengths               []importLength
	create, update, apply bool
	queue                 bool
	api                   bool
	createMatches         []importAlias
	formats               []excel.Format
	policy                func(context.Context) error
	maxRows               int
	maxBytes              int64
	limitsSet             bool
	columns               map[string]*importColumn
}

// ImportOptions declares a bounded model-backed preview. Configuration is frozen at registration.
type ImportOptions[T any] struct {
	cfg            importConfig
	uniqueScope    func(context.Context, *model.Builder[T]) *model.Builder[T]
	uniqueResolver func(context.Context, string, []any) ([]string, error)
}

// Import opts in to an authorized spreadsheet preview.
func Import[T any]() *ImportOptions[T] {
	return &ImportOptions[T]{}
}

// Observe measures reads, batch validation and writes for this import.
func (o *ImportOptions[T]) Observe(observer telemetry.ImportObserver) *ImportOptions[T] {
	o.cfg.observer = observer
	return o
}

// Fields declares required public input keys in display order.
func (o *ImportOptions[T]) Fields(keys ...string) *ImportOptions[T] {
	o.cfg.fields = slices.Clone(keys)
	return o
}

// DecimalMoney opts the listed minor-unit currency integer fields into exact
// decimal parsing (for example "1250.50" -> 125050) during spreadsheet import.
func (o *ImportOptions[T]) DecimalMoney(keys ...string) *ImportOptions[T] {
	o.cfg.decimalMoney = append(o.cfg.decimalMoney, keys...)
	return o
}

// MatchField binds a match-only key to a readable has_one text projection.
func (o *ImportOptions[T]) MatchField(key, projection string) *ImportOptions[T] {
	o.cfg.aliases = append(o.cfg.aliases, importAlias{key, projection})
	return o
}

// ResolveBy looks up an explicit belongs-to field by an exact, readable text field of the target resource.
func (o *ImportOptions[T]) ResolveBy(key, target, field string) *ImportOptions[T] {
	o.cfg.relations = append(o.cfg.relations, importResolution{key, target, field})
	return o
}

// MatchBy identifies one existing record by the combined values of these keys.
func (o *ImportOptions[T]) MatchBy(keys ...string) *ImportOptions[T] {
	o.cfg.match = slices.Clone(keys)
	return o
}

// Unique checks each field separately, including records in the trash.
// Each field uses a batched IN lookup. Matches must be readable. Enable this
// only for callers allowed to learn whether a submitted value is in use.
func (o *ImportOptions[T]) Unique(keys ...string) *ImportOptions[T] {
	o.cfg.unique = slices.Clone(keys)
	return o
}

// UniqueScope adds grouped WHERE conditions to unique lookups only. It cannot
// widen the resource scope. A callback returning nil aborts the import.
func (o *ImportOptions[T]) UniqueScope(scope func(context.Context, *model.Builder[T]) *model.Builder[T]) *ImportOptions[T] {
	o.uniqueScope = scope
	return o
}

// UniqueResolver replaces the default IN search with a host lookup. It receives
// the public field key and distinct string, int64 or bool values (NULL separately
// as []any{nil}). Return all candidate resource IDs as canonical strings or an
// error. Flint rereads only these IDs within both scopes, authorizes the rows
// and field, then compares the stored values. The lookup must be safe to repeat.
func (o *ImportOptions[T]) UniqueResolver(resolve func(context.Context, string, []any) ([]string, error)) *ImportOptions[T] {
	o.uniqueResolver = resolve
	return o
}

// MaxLength limits one or more text inputs by character count after normalization.
func (o *ImportOptions[T]) MaxLength(chars int, keys ...string) *ImportOptions[T] {
	for _, key := range keys {
		o.cfg.lengths = append(o.cfg.lengths, importLength{key, chars})
	}
	return o
}

// AllowCreate permits predicting a create when there is no match.
func (o *ImportOptions[T]) AllowCreate() *ImportOptions[T] {
	o.cfg.create = true
	return o
}

// AllowUpdate permits predicting an update for a single authorized match.
func (o *ImportOptions[T]) AllowUpdate() *ImportOptions[T] {
	o.cfg.update = true
	return o
}

// AllowApply opts into confirmed, transactional writes. The model must have
// revisions, history and database uniqueness for the declared match key.
func (o *ImportOptions[T]) AllowApply() *ImportOptions[T] {
	o.cfg.apply = true
	return o
}

// AllowQueue enables background previews and, with AllowApply, confirmed
// writes. Separate writers need the execution table from ImportMigrations.
func (o *ImportOptions[T]) AllowQueue() *ImportOptions[T] {
	o.cfg.queue = true
	return o
}

// CreateMatchField initializes the nullable text column underlying a read-only
// MatchField projection on creation only. It never enables general form writes.
func (o *ImportOptions[T]) CreateMatchField(key, column string) *ImportOptions[T] {
	o.cfg.createMatches = append(o.cfg.createMatches, importAlias{key, column})
	return o
}

// Formats restricts the input formats. The default accepts CSV and XLSX.
func (o *ImportOptions[T]) Formats(formats ...excel.Format) *ImportOptions[T] {
	o.cfg.formats = append([]excel.Format{}, formats...)
	return o
}

// Authorize adds a host policy. This is required when Access is absent.
func (o *ImportOptions[T]) Authorize(policy func(context.Context) error) *ImportOptions[T] {
	o.cfg.policy = policy
	return o
}

// Limits sets the maximum number of data rows and encoded file bytes.
func (o *ImportOptions[T]) Limits(rows int, size int64) *ImportOptions[T] {
	o.cfg.maxRows, o.cfg.maxBytes, o.cfg.limitsSet = rows, size, true
	return o
}

func (s *store[T]) bindImport() error {
	if s.options.Import == nil {
		return nil
	}
	opts := *s.options.Import
	cfg := opts.cfg
	if len(cfg.unique) == 0 && (opts.uniqueScope != nil || opts.uniqueResolver != nil) {
		return errors.New("import: UniqueScope and UniqueResolver require Unique fields")
	}
	if err := cfg.compile(
		reflect.TypeFor[T](), s.fields, s.slugs, s.HasReactiveForm(), s.descriptor.Versioned, s.HasJournalHistory(),
	); err != nil {
		return err
	}
	relKeys := make([]string, len(s.relations))
	relSources := make([]any, len(s.relations))
	relNames := make([]string, len(s.relations))
	for i, r := range s.relations {
		relKeys[i] = r.field.field.Key
		relSources[i] = r.source
		if i < len(s.options.Relations) {
			relNames[i] = s.options.Relations[i].name
		}
	}
	drv := importDriver{
		resourceKey:      s.descriptor.Key,
		descriptorFields: s.descriptor.Fields,
		fields:           s.fields,
		key:              s.key,
		revision:         s.revision,
		versioned:        s.descriptor.Versioned,
		connection:       s.options.Connection,
		relationKeys:     relKeys,
		relationSources:  relSources,
		relationNames:    relNames,
		authorizeOp:      s.Authorize,
		schemaPolicy:     s.schemaFieldPolicy,
		writeContext:     s.writeContext,
		historyEnabled:   s.historyEnabled,
		authorizeRow: func(ctx context.Context, op resource.Operation, raw any) error {
			ptr, err := asRowPtr[T](raw)
			if err != nil {
				return err
			}
			return s.authorize(ctx, op, ptr)
		},
		checkAccess: func(ctx context.Context, op resource.Operation, raw any) error {
			ptr, err := asRowPtr[T](raw)
			if err != nil {
				return err
			}
			if err = s.checkAccess(ctx, op, ptr); err != nil || op != resource.Import {
				return err
			}
			return s.checkImportMatchFields(ctx, ptr)
		},
		recordPolicy: func(ctx context.Context, fp resolvedFieldPolicy, raw any) (resolvedFieldPolicy, error) {
			row, err := asRowVal[T](raw)
			if err != nil {
				return resolvedFieldPolicy{}, err
			}
			return s.recordFieldPolicy(ctx, fp, row)
		},
		isTrashed: func(raw any) bool {
			row, err := asRowVal[T](raw)
			return err == nil && s.isTrashed(row)
		},
		dropUnchanged: func(raw any, values map[string]any) {
			if row, err := asRowVal[T](raw); err == nil {
				s.dropUnchanged(row, values)
			}
		},
		checkRevision: func(ctx context.Context, raw any, expected string) error {
			row, err := asRowVal[T](raw)
			if err != nil {
				return err
			}
			return s.checkRevision(ctx, row, expected)
		},
		lockBulkUpdate: func(ctx context.Context, id string) (any, error) {
			row, err := s.lockBulkUpdate(ctx, id)
			if err != nil {
				return nil, err
			}
			return &row, nil
		},
		emptyCollation: func(ctx context.Context, column string) (string, []any, error) {
			dialect := db.From(ctx).Dialect()
			return model.Query[T]().WhereRaw("1 = 0").Select().
				SelectRaw(dialect.Quote(column) + " AS file_value, 0 AS input_index").ToSQL(ctx)
		},
		matchBatch: s.importMatchBatch,
		uniqueLookup: func(ctx context.Context, checks []uniqueCheck) error {
			return s.importUniqueLookup(ctx, &opts, checks)
		},
		visitRows:      s.importVisitRows,
		validateLine:   s.importValidateLine,
		startWritePlan: s.startImportWritePlan,
	}
	s.importer = &modelImporter{drv: drv, cfg: cfg}
	return nil
}

func asRowVal[T any](raw any) (T, error) {
	if row, ok := raw.(T); ok {
		return row, nil
	}
	if ptr, ok := raw.(*T); ok && ptr != nil {
		return *ptr, nil
	}
	var zero T
	return zero, errors.New("unexpected import record type")
}

func asRowPtr[T any](raw any) (*T, error) {
	if ptr, ok := raw.(*T); ok && ptr != nil {
		return ptr, nil
	}
	if row, ok := raw.(T); ok {
		return &row, nil
	}
	return nil, errors.New("unexpected import record type")
}

func (s *store[T]) importQuery(ctx context.Context) (*model.Builder[T], error) {
	q, err := s.mutationScope(ctx)
	if err != nil {
		return nil, err
	}
	return s.visible(ctx, q)
}

func (s *store[T]) checkWidgetMatches(ctx context.Context, rows []T) error {
	w := s.widgetScope(ctx)
	if w == nil || len(w.required) == 0 || len(rows) == 0 {
		return nil
	}
	var err error
	refs := make([]resource.RevisionedID, len(rows))
	for i, row := range rows {
		refs[i].ID, err = s.id(reflect.ValueOf(row))
		if err != nil {
			return err
		}
	}
	scoped, err := s.importQuery(ctx)
	if err != nil {
		return err
	}
	found, err := s.selectionRows(ctx, scoped, refs)
	if err != nil {
		return err
	}
	if len(found) != len(refs) {
		return resource.ErrForbidden
	}
	return nil
}

func (s *store[T]) importMatchBatch(ctx context.Context, o *importConfig, batch []*importLine) ([][]any, error) {
	matches := make([][]any, len(batch))
	wanted := make(map[string][]int, len(batch))
	for i, l := range batch {
		if l.Status == "" {
			key := importKey(o.match, l.keys)
			wanted[key] = append(wanted[key], i)
		}
	}
	if len(wanted) == 0 {
		return matches, nil
	}
	// Look up matches across the visible resource first. A record outside
	// this widget is an inaccessible match, never a new record.
	q, err := s.importQuery(withoutWidget(ctx))
	if err != nil {
		return nil, err
	}
	for _, alias := range o.aliases {
		q = q.With(o.columns[alias.key].projection.name)
	}
	q = q.WhereGroup(func(group *model.Builder[T]) *model.Builder[T] {
		for _, l := range batch {
			if l.Status != "" {
				continue
			}
			group = group.OrWhereGroup(func(pair *model.Builder[T]) *model.Builder[T] {
				for _, key := range o.match {
					c := o.columns[key]
					if p := c.projection; p != nil {
						pair = matchProjection(pair, p, l.Values[key], l.keys[key])
					} else {
						pair = pair.WhereEq(c.field.Column, l.values[c.field.Column])
					}
				}
				return pair
			})
		}
		return group
	})
	rows, err := q.Limit(importQueryLimit + 1).Get(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) > importQueryLimit {
		return nil, importing.ErrLimit
	}
	if err := s.checkWidgetMatches(ctx, rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, i := range o.matchIndices(reflect.ValueOf(row), wanted, batch) {
			if len(matches[i]) < 2 {
				matches[i] = append(matches[i], row)
			}
		}
	}
	return matches, nil
}

func (s *store[T]) importVisitRows(ctx context.Context, ids []string, visit func(int, any) error) error {
	offset := 0
	for batch := range slices.Chunk(ids, importBatchSize) {
		q, err := s.importQuery(ctx)
		if err != nil {
			return err
		}
		rows, err := s.trashScope(q, false).WhereIn(s.key.field.Column, batch).Get(ctx)
		if err != nil {
			return err
		}
		byID := make(map[string]*T, len(rows))
		for i := range rows {
			id, err := s.id(reflect.ValueOf(rows[i]))
			if err != nil {
				return err
			}
			byID[id] = &rows[i]
		}
		for i, id := range batch {
			var row any
			if found := byID[id]; found != nil {
				row = found
			}
			if err := visit(offset+i, row); err != nil {
				return err
			}
		}
		offset += len(batch)
	}
	return nil
}

func (s *store[T]) importValidateLine(
	ctx context.Context,
	op resource.Operation,
	matched any,
	line *importLine,
	cfg *importConfig,
	schemaFP resolvedFieldPolicy,
	checkFieldWrite func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
) error {
	if op == resource.Create && !cfg.create || op == resource.Update && !cfg.update {
		return resource.ErrForbidden
	}
	if op == resource.Create {
		return s.importValidateCreate(ctx, line, cfg, schemaFP, checkFieldWrite)
	}
	candidate, err := asRowVal[T](matched)
	if err != nil {
		return err
	}
	if err := s.authorize(ctx, op, &candidate); err != nil {
		return err
	}
	rowFP, err := s.recordFieldPolicy(ctx, schemaFP, candidate)
	if err != nil {
		return err
	}
	if err := checkFieldWrite(op, &candidate, line.values, rowFP); err != nil {
		return err
	}
	// Mirror recordupdate.Run without dropping inputs needed later by
	// uniqueness checks. Unchanged fields are not edits to locked controls.
	result, err := s.evaluateUpdateCandidate(withResolvedFieldPolicy(ctx, rowFP), candidate, line.values, candidateOptions[T]{
		CloneChanges:     true,
		DiscardUnchanged: true,
		SkipUnchanged:    true,
		IsPatch:          true,
		AccessOps:        []resource.Operation{resource.List, resource.Import, op},
	})
	if err == nil && s.options.BeforeSave != nil && len(cfg.unique) != 0 {
		// Preserve the original inputs for authorization and the actual write.
		line.postUpdate = result.Changes
	}
	return err
}

func (s *store[T]) importValidateCreate(
	ctx context.Context,
	line *importLine,
	cfg *importConfig,
	schemaFP resolvedFieldPolicy,
	checkFieldWrite func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
) error {
	op := resource.Create
	if err := s.Authorize(ctx, op); err != nil {
		return err
	}
	if err := checkFieldWrite(op, nil, line.values, schemaFP); err != nil {
		return err
	}
	var candidate T
	cfg.initializeMatchValue(reflect.ValueOf(&candidate).Elem(), line)
	if s.descriptor.Versioned {
		reflect.ValueOf(&candidate).Elem().FieldByIndex(s.revision.index).SetInt(1)
	}
	candidate = s.applyCandidate(candidate, nil, op, line.values)
	// Check the submitter's permissions against their inputs. The host can
	// populate additional private columns without delegating them to callers.
	line.inputs = line.values
	if s.options.BeforeSave != nil {
		line.values = maps.Clone(line.inputs)
		if err := s.beforeSave(ctx, op, &candidate, line.values); err != nil {
			return err
		}
		// Keep the host's fully initialized row for this validation pass.
		// Reconstructing it from writable inputs loses server-owned fields
		// such as the tenant used by Scope. Preview discards it per batch.
		line.candidate = candidate
	}
	rowFP, err := s.recordFieldPolicy(ctx, schemaFP, candidate)
	if err != nil {
		return err
	}
	if err := checkFieldWrite(op, nil, line.inputs, rowFP); err != nil {
		return err
	}
	for _, permission := range []resource.Operation{resource.List, resource.Import, op} {
		var err error
		if cfg.api {
			err = s.authorizeImportRow(ctx, permission, &candidate)
		} else {
			err = s.importer.drv.checkAccess(ctx, permission, &candidate)
		}
		if err != nil {
			return err
		}
	}
	if err := s.checkFormRules(op, candidate, line.values); err != nil {
		return err
	}
	return s.validateModel(withResolvedFieldPolicy(ctx, schemaFP), op, candidate)
}

func (s *store[T]) startImportWritePlan(
	ctx context.Context,
	confirmation importing.Confirmation,
	schemaFP resolvedFieldPolicy,
	cfg *importConfig,
	checkImported func(context.Context, *importLine, any) error,
	checkSource func(context.Context, *importLine, any) error,
	checkFieldWrite func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
) (func(context.Context, *importLine) (string, string, error), func(context.Context) error) {
	plan := s.batchPlan(ctx, "import")
	// Each changed import row needs an event in the same transaction as the receipt.
	plan.requireHistory = true
	// Unchanged rows and final validation can consume the remaining window.
	// Only the first actual create or update must start before the deadline.
	plan.beforeWrite = func() error {
		if !confirmation.CanStartWrite(ctx) {
			return importing.ErrStale
		}
		return nil
	}
	writeLine := func(tx context.Context, line *importLine) (string, string, error) {
		plan.checkScope = func(scopeCtx context.Context, row *T) error {
			if err := checkImported(scopeCtx, line, row); err != nil {
				return err
			}
			line.stored = cfg.storedDigestValue(reflect.ValueOf(row).Elem())
			return nil
		}
		if line.Status == string(resource.Create) {
			return s.importWriteCreate(tx, line, &plan, cfg, schemaFP, checkFieldWrite)
		}
		return s.importWriteUpdate(tx, line, &plan, schemaFP, checkSource, checkFieldWrite)
	}
	flush := func(tx context.Context) error {
		return s.flushHistory(tx, plan.history)
	}
	return writeLine, flush
}

func (s *store[T]) importWriteCreate(
	tx context.Context,
	line *importLine,
	plan *writePlan[T],
	cfg *importConfig,
	schemaFP resolvedFieldPolicy,
	checkFieldWrite func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
) (recordID, status string, err error) {
	if err := s.Authorize(tx, resource.Create); err != nil {
		return "", "", err
	}
	var row T
	target := reflect.ValueOf(&row).Elem()
	if candidate, ok := line.candidate.(T); ok {
		row = candidate
	} else {
		s.assign(target, line.values, resource.Create, false)
	}
	cfg.initializeMatchValue(target, line)
	target.FieldByIndex(s.revision.index).SetInt(1)
	// A preceding row's hook may have changed the record policy since
	// validation. Check the complete candidate immediately before writing.
	rowFP, err := s.recordFieldPolicy(tx, schemaFP, row)
	if err != nil {
		return "", "", err
	}
	if err := checkFieldWrite(resource.Create, nil, line.inputs, rowFP); err != nil {
		return "", "", err
	}
	if err := plan.checkScope(tx, &row); err != nil {
		return "", "", err
	}
	createPlan := *plan
	createPlan.skipBeforeSave = true
	record, err := s.createInTransaction(withResolvedFieldPolicy(tx, schemaFP), row, line.values, resource.Mutation{}, createPlan)
	if err == nil {
		plan.beforeWrite = nil
	}
	return record.ID, importCreated, err
}

func (s *store[T]) importWriteUpdate(
	tx context.Context,
	line *importLine,
	plan *writePlan[T],
	schemaFP resolvedFieldPolicy,
	checkSource func(context.Context, *importLine, any) error,
	checkFieldWrite func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
) (recordID, status string, err error) {
	// Recheck the locked source after preceding hooks, before discarding
	// unchanged values. A hook must not silently turn a write into a no-op.
	ops := s.operationsFor(resource.Mutation{}, *plan)
	expected := strconv.FormatInt(line.revision, 10)
	outcome, err := recordupdate.Run(tx, ops, line.id, expected, func(row T) (map[string]any, error) {
		if err := checkSource(tx, line, &row); err != nil {
			return nil, err
		}
		rowFP, err := s.recordFieldPolicy(tx, schemaFP, row)
		if err != nil {
			return nil, err
		}
		if err := checkFieldWrite(resource.Update, &row, line.values, rowFP); err != nil {
			return nil, err
		}
		return line.values, s.validateRelations(tx, line.values)
	})
	if err != nil {
		return "", "", err
	}
	if !outcome.Changed {
		return line.id, importUnchanged, nil
	}
	plan.beforeWrite = nil
	return line.id, importUpdated, nil
}

func (s *store[T]) ImportFormats() []excel.Format {
	if s.importer == nil {
		return nil
	}
	return s.importer.ImportFormats()
}

func (s *store[T]) ImportMaxBytes() int64 {
	if s.importer == nil {
		return 0
	}
	return s.importer.ImportMaxBytes()
}

func (s *store[T]) CanQueueImport() bool {
	return s.importer != nil && s.importer.CanQueueImport()
}

func (s *store[T]) CanApplyImport() bool {
	return s.importer != nil && s.importer.CanApplyImport()
}

// ImportConnection is nil when the panel owns the import receipts.
func (s *store[T]) ImportConnection() *db.DB { return s.options.Connection }

// PrepareImport binds validation to the same authorized context as the requesting transport.
func (s *store[T]) PrepareImport(ctx context.Context) (func(importing.Request) (importing.Preview, error), error) {
	if s.importer == nil {
		return nil, resource.ErrForbidden
	}
	if s.widget != nil {
		ctx = s.widget.Context(ctx)
	}
	return s.importer.PrepareImport(ctx)
}

func (s *store[T]) PrepareImportApply(ctx context.Context) (func(importing.ApplyRequest) (importing.Report, error), error) {
	if s.importer == nil {
		return nil, resource.ErrForbidden
	}
	if s.widget != nil {
		ctx = s.widget.Context(ctx)
	}
	return s.importer.PrepareImportApply(ctx)
}

// ReadImportReport reauthorizes a committed import without a path to a new write.
func (s *store[T]) ReadImportReport(ctx context.Context, in importing.ApplyRequest) (importing.Report, error) {
	if s.importer == nil {
		return importing.Report{}, resource.ErrForbidden
	}
	if s.widget != nil {
		ctx = s.widget.Context(ctx)
	}
	return s.importer.ReadImportReport(ctx, in)
}

func (s *store[T]) bindImportTargets(resources map[string]Compiled) error {
	if s.importer == nil {
		return nil
	}
	return s.importer.bindImportTargets(resources)
}

func (o *importConfig) compile(
	typ reflect.Type, fields []binding, slugs []slugPlan, hasReactive, versioned, hasJournalHistory bool,
) error {
	if hasReactive {
		return errors.New("import requires a resource without reactive fields or repeaters")
	}
	if err := o.defaults(); err != nil {
		return err
	}
	o.fields, o.match, o.unique = slices.Clone(o.fields), slices.Clone(o.match), slices.Clone(o.unique)
	o.relations, o.aliases = slices.Clone(o.relations), slices.Clone(o.aliases)
	o.columns = make(map[string]*importColumn, len(o.fields))
	for _, key := range o.fields {
		b, ok := o.importField(typ, fields, key)
		if !ok || !publicKey.MatchString(key) || o.columns[key] != nil {
			return fmt.Errorf("invalid or duplicate import field %q", key)
		}
		o.columns[key] = &importColumn{key: key, binding: b}
	}
	o.planFields = slices.Clone(o.fields)
	for _, p := range slugs {
		key := p.target.field.Key
		if !o.create || !p.target.field.Create || o.columns[key] != nil ||
			!slices.ContainsFunc(p.sources, func(b binding) bool { return o.columns[b.field.Key] != nil }) {
			continue
		}
		o.derivedSlugs = append(o.derivedSlugs, p)
		o.columns[key] = &importColumn{key: key, binding: p.target}
		o.planFields = append(o.planFields, key)
	}
	if err := o.validateKeys(); err != nil {
		return err
	}
	if err := o.bindApply(typ, fields, versioned, hasJournalHistory); err != nil {
		return err
	}
	for _, limit := range o.lengths {
		c := o.columns[limit.key]
		if c == nil || c.maxChars != 0 || limit.chars < 1 || c.field.Kind != resource.Text && c.field.Kind != resource.Textarea {
			return fmt.Errorf("invalid import length limit for %q", limit.key)
		}
		c.maxChars = limit.chars
	}
	o.lengths = nil
	if err := o.bindDecimalMoneyColumns(); err != nil {
		return err
	}
	o.decimalMoney = nil
	for _, b := range fields {
		if o.create && b.field.Create && b.field.Required && o.columns[b.field.Key] == nil {
			return fmt.Errorf("missing required import field %q", b.field.Key)
		}
	}
	return nil
}

func (o *importConfig) defaults() error {
	if len(o.fields) == 0 || len(o.fields) > 64 || len(o.match) == 0 || (!o.create && !o.update) {
		return errors.New("import requires 1–64 fields, a match key and at least one operation")
	}
	if !o.limitsSet {
		o.maxRows, o.maxBytes = 5000, 5<<20
	}
	if o.maxRows < 1 || o.maxBytes < 1 || o.maxBytes > 1<<30 {
		return errors.New("invalid import limits")
	}
	if o.formats == nil {
		o.formats = []excel.Format{excel.CSV, excel.XLSX}
	}
	if len(o.formats) == 0 {
		return errors.New("missing import formats")
	}
	for i, format := range o.formats {
		if format != excel.CSV && format != excel.XLSX || slices.Contains(o.formats[:i], format) {
			return fmt.Errorf("invalid or duplicate import format %q", format)
		}
	}
	o.formats = slices.Clone(o.formats)
	return nil
}

func (o *importConfig) importField(typ reflect.Type, fields []binding, key string) (binding, bool) {
	for _, alias := range o.aliases {
		if alias.key == key {
			if slices.ContainsFunc(fields, func(b binding) bool { return b.field.Key == key }) {
				return binding{}, false
			}
			return importProjection(typ, fields, alias.projection)
		}
	}
	for _, b := range fields {
		if b.field.Key != key {
			continue
		}
		writable := (!o.create || b.field.Create) && (!o.update || b.field.Update)
		supported := b.relation || b.field.Kind == resource.Text || b.field.Kind == resource.Integer ||
			b.field.Kind == resource.Select || b.field.Kind == resource.Boolean || b.field.Kind == resource.Textarea
		return b, writable && supported && !b.customInitialDecoder() && b.field.Upload == nil
	}
	return binding{}, false
}

func importProjection(typ reflect.Type, fields []binding, key string) (binding, bool) {
	for _, b := range fields {
		if b.field.Key == key && b.projection != nil {
			// A belongs_to lookup must go through ResolveBy and both resources' policies.
			related := typ.FieldByIndex(b.projection.index)
			kind, _, _ := strings.Cut(related.Tag.Get("model"), ",")
			return b, kind == hasOneKind && related.Type.Kind() == reflect.Pointer && importVisible(b.field)
		}
	}
	return binding{}, false
}

func (o *importConfig) validateKeys() error {
	for i, key := range o.match {
		c := o.columns[key]
		if c == nil || !slices.Contains(o.fields, key) || !c.searchable() || slices.Contains(o.match[:i], key) {
			return fmt.Errorf("invalid import match key %q", key)
		}
	}
	for i, key := range o.unique {
		c := o.columns[key]
		if c == nil || c.projection != nil || c.relation || !c.searchable() || slices.Contains(o.unique[:i], key) {
			return fmt.Errorf("invalid unique import field %q", key)
		}
	}
	for i, a := range o.aliases {
		if !slices.Contains(o.match, a.key) || slices.ContainsFunc(o.aliases[:i], func(b importAlias) bool {
			return b.key == a.key || b.projection == a.projection
		}) {
			return fmt.Errorf("invalid import match projection %q", a.key)
		}
	}
	return nil
}

// Lookups must not turn a hidden value or a redacting formatter into a search oracle.
func (c *importColumn) searchable() bool {
	// Belongs-to fields can be displayed through a projection. Check the
	// corresponding resource and physical column when targets are bound.
	return c.projection != nil || c.relation || c.readablePrimitive() && !c.field.HideOnIndex
}

func importVisible(f resource.Field) bool {
	return f.Read && !f.HideOnIndex && f.ListText == nil && f.Component == "" && f.Display == ""
}

func (o *importConfig) bindDecimalMoneyColumns() error {
	for _, key := range o.decimalMoney {
		c := o.columns[key]
		if c == nil || c.field.Kind != resource.Integer {
			return fmt.Errorf("invalid decimal money import field %q", key)
		}
		if curKey := c.field.CurrencyColumn; curKey != "" {
			curCol := o.columns[curKey]
			if curCol == nil || curCol.projection != nil || curCol.relation {
				return fmt.Errorf("decimal money import field %q requires currency column %q in Import.Fields", key, curKey)
			}
		}
		c.decimalMoney = true
	}
	return nil
}

func (o *importConfig) includeDecimalCurrencyColumns(allowed []string, fp resolvedFieldPolicy) ([]string, error) {
	for _, key := range slices.Clone(allowed) {
		col := o.columns[key]
		if !col.decimalMoney || col.field.CurrencyColumn == "" {
			continue
		}
		curKey := col.field.CurrencyColumn
		curCol := o.columns[curKey]
		if curCol == nil || !fp.canRead(curCol.field) {
			return nil, resource.ErrForbidden
		}
		if !slices.Contains(allowed, curKey) {
			allowed = append(allowed, curKey)
		}
	}
	return allowed, nil
}

func (o *importConfig) allowedFieldsFor(fp resolvedFieldPolicy) ([]string, error) {
	if !fp.restricted {
		return o.fields, nil
	}
	for _, key := range o.match {
		if !fp.canRead(o.columns[key].field) {
			return nil, resource.ErrForbidden
		}
	}
	for _, key := range o.unique {
		if !fp.canRead(o.columns[key].field) {
			return nil, resource.ErrForbidden
		}
	}
	allowed := make([]string, 0, len(o.fields))
	hasWritable := false
	for _, key := range o.fields {
		col := o.columns[key]
		if col.projection != nil {
			if fp.canRead(col.field) {
				allowed = append(allowed, key)
			}
			continue
		}
		writable := o.create && fp.canCreate(col.field) || o.update && fp.canUpdate(col.field)
		if writable {
			hasWritable = true
			allowed = append(allowed, key)
			continue
		}
		if slices.Contains(o.match, key) && fp.canRead(col.field) {
			allowed = append(allowed, key)
		}
	}
	if len(allowed) == 0 || !hasWritable {
		return nil, resource.ErrForbidden
	}
	return o.includeDecimalCurrencyColumns(allowed, fp)
}

func (o *importConfig) inputFieldsFor(allowed []string) []importing.Field {
	fields := make([]importing.Field, 0, len(allowed))
	for _, key := range allowed {
		f := o.columns[key].field
		fields = append(fields, importing.Field{Key: key, Label: f.Label, Labels: f.Labels})
	}
	return fields
}

func validCurrencyCode(code string) bool {
	s := strings.TrimSpace(code)
	if len(s) != 3 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

func currencyExponent(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF", "UGX", "UYI", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	default:
		return 2
	}
}

func parseDecimalMinorUnits(raw string, exp int) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	neg := false
	switch s[0] {
	case '-':
		neg = true
		s = s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if hasDot && strings.Contains(frac, ".") {
		return 0, false
	}
	if whole == "" && frac == "" {
		return 0, false
	}
	if whole == "" {
		whole = "0"
	}
	if len(frac) > exp {
		return 0, false
	}
	for _, r := range whole {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	for _, r := range frac {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	padded := frac + strings.Repeat("0", exp-len(frac))
	combined := whole + padded
	if neg {
		combined = "-" + combined
	}
	val, err := strconv.ParseInt(combined, 10, 64)
	if err != nil || (val == math.MinInt64 && !neg) {
		return 0, false
	}
	return val, true
}

type importDriver struct {
	resourceKey      string
	descriptorFields []resource.Field
	fields           []binding
	key              binding
	revision         binding
	versioned        bool
	connection       *db.DB
	relationKeys     []string
	relationSources  []any
	relationNames    []string
	authorizeOp      func(context.Context, resource.Operation) error
	authorizeRow     func(context.Context, resource.Operation, any) error
	checkAccess      func(context.Context, resource.Operation, any) error
	schemaPolicy     func(context.Context) (resolvedFieldPolicy, error)
	recordPolicy     func(context.Context, resolvedFieldPolicy, any) (resolvedFieldPolicy, error)
	writeContext     func(context.Context) (context.Context, error)
	historyEnabled   func(context.Context) bool
	isTrashed        func(any) bool
	dropUnchanged    func(any, map[string]any)
	checkRevision    func(context.Context, any, string) error
	lockBulkUpdate   func(context.Context, string) (any, error)
	emptyCollation   func(context.Context, string) (string, []any, error)
	matchBatch       func(context.Context, *importConfig, []*importLine) ([][]any, error)
	uniqueLookup     func(context.Context, []uniqueCheck) error
	visitRows        func(context.Context, []string, func(int, any) error) error
	validateLine     func(
		context.Context, resource.Operation, any, *importLine, *importConfig, resolvedFieldPolicy,
		func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
	) error
	startWritePlan func(
		context.Context, importing.Confirmation, resolvedFieldPolicy, *importConfig,
		func(context.Context, *importLine, any) error,
		func(context.Context, *importLine, any) error,
		func(resource.Operation, any, db.Values, resolvedFieldPolicy) error,
	) (func(context.Context, *importLine) (string, string, error), func(context.Context) error)
}

type modelImporter struct {
	drv importDriver
	cfg importConfig
}

func (m *modelImporter) ImportFormats() []excel.Format { return slices.Clone(m.cfg.formats) }
func (m *modelImporter) ImportMaxBytes() int64         { return m.cfg.maxBytes }
func (m *modelImporter) CanQueueImport() bool          { return m.cfg.queue }
func (m *modelImporter) CanApplyImport() bool          { return m.cfg.apply }
func (m *modelImporter) ImportConnection() *db.DB      { return m.drv.connection }

// Force reads to the writer on both connections. Keeping the declared
// handle also preserves transaction identity for scopes using On.
func (m *modelImporter) importWriter(ctx context.Context) (context.Context, error) {
	if m.drv.connection == nil {
		return db.Writer(ctx), nil
	}
	return m.drv.writeContext(panelstore.OperationWriter(ctx))
}

func (m *modelImporter) PrepareImport(ctx context.Context) (func(importing.Request) (importing.Preview, error), error) {
	if err := m.authorizeImport(ctx); err != nil {
		return nil, err
	}
	return func(req importing.Request) (importing.Preview, error) {
		if !slices.Contains(m.cfg.formats, req.Format) {
			return importing.Preview{}, importing.ErrInvalid
		}
		writer, err := m.importWriter(ctx)
		if err != nil {
			return importing.Preview{}, err
		}
		fp, allowed, err := m.importSchemaFor(writer)
		if err != nil {
			return importing.Preview{}, err
		}
		return m.previewImportFor(writer, req, m.cfg.inputFieldsFor(allowed), allowed, fp)
	}, nil
}

func (m *modelImporter) importSchemaFor(ctx context.Context) (resolvedFieldPolicy, []string, error) {
	fp, err := m.drv.schemaPolicy(ctx)
	if err != nil {
		return resolvedFieldPolicy{}, nil, err
	}
	allowed, err := m.cfg.allowedFieldsFor(fp)
	if err != nil {
		return resolvedFieldPolicy{}, nil, err
	}
	return fp, allowed, nil
}

func (m *modelImporter) authorizeImport(ctx context.Context) error {
	if !accesscheck.AllowsMutation(ctx) || accesscheck.From(ctx) == nil && m.cfg.policy == nil {
		return resource.ErrForbidden
	}
	for _, op := range []resource.Operation{resource.List, resource.Import} {
		if err := m.drv.authorizeOp(ctx, op); err != nil {
			return err
		}
	}
	if m.cfg.policy != nil {
		if err := m.cfg.policy(writeAuthorityContext(ctx)); err != nil {
			return err
		}
	}
	_, allowed, err := m.importSchemaFor(ctx)
	if err != nil {
		return err
	}
	for _, spec := range m.cfg.relations {
		if !slices.Contains(allowed, spec.key) {
			continue
		}
		target := m.cfg.columns[spec.key].target
		if target == nil {
			return resource.ErrForbidden
		}
		if err := target.Authorize(ctx, resource.List); err != nil {
			return err
		}
	}
	return nil
}
