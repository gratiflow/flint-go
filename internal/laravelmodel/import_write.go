package laravelmodel

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	importCreated   = "created"
	importUpdated   = "updated"
	importUnchanged = "unchanged"
)

func compareImportIDs(a, b *importLine) int { return strings.Compare(a.id, b.id) }

// Resolve again under locks. An exact name may have moved to a different
// seller between the non-locking plan query and this transaction's writes.
func (o *importConfig) lockImportRelationsFor(ctx context.Context, lines []*importLine, allowed []string) error {
	for _, spec := range o.relations {
		if !slices.Contains(allowed, spec.key) {
			continue
		}
		expected := make(map[string]string)
		for _, line := range lines {
			name, id := line.Values[spec.key], line.keys[spec.key]
			if prev := expected[name]; prev != "" && prev != id {
				return importing.ErrStale
			}
			expected[name] = id
		}
		for names := range slices.Chunk(slices.Sorted(maps.Keys(expected)), importBatchSize) {
			found, err := o.columns[spec.key].resolve(ctx, names, true)
			if err != nil {
				return err
			}
			for _, name := range names {
				if found[name] != expected[name] {
					return importing.ErrStale
				}
			}
		}
	}
	return nil
}

func (m *modelImporter) checkImportedRow(ctx context.Context, line *importLine, row any) error {
	for _, op := range []resource.Operation{resource.List, resource.Import} {
		if err := m.drv.checkAccess(ctx, op, row); err != nil {
			return err
		}
	}
	o := &m.cfg
	rv := reflect.Indirect(reflect.ValueOf(row))
	for _, key := range o.match {
		c := o.columns[key]
		b := c.binding
		if c.createMatch != nil {
			b = *c.createMatch
		}
		if importValue(rv, b) != line.keys[key] {
			return importing.ErrStale
		}
	}
	return nil
}

func (m *modelImporter) checkLockedImportFor(ctx context.Context, line *importLine, schemaFP resolvedFieldPolicy) error {
	row, err := m.drv.lockBulkUpdate(ctx, line.id)
	if err != nil {
		return err
	}
	if err := m.checkImportSource(ctx, line, row); err != nil {
		return err
	}
	if err := m.drv.authorizeRow(ctx, resource.Update, row); err != nil {
		return err
	}
	rowFP, err := m.drv.recordPolicy(ctx, schemaFP, row)
	if err != nil {
		return err
	}
	if err := m.checkImportFieldWrite(resource.Update, row, line.values, rowFP); err != nil {
		return err
	}
	return m.drv.checkRevision(ctx, row, strconv.FormatInt(line.revision, 10))
}

func (m *modelImporter) checkImportSource(ctx context.Context, line *importLine, row any) error {
	if err := m.checkImportedRow(ctx, line, row); err != nil {
		return err
	}
	if line.stored != m.cfg.storedDigestValue(reflect.Indirect(reflect.ValueOf(row))) {
		return importing.ErrStale
	}
	return nil
}

func (m *modelImporter) writeImportFor(
	ctx context.Context, lines []*importLine, confirmation importing.Confirmation, schemaFP resolvedFieldPolicy,
) (importReceipt, error) {
	writeLine, flush := m.drv.startWritePlan(
		ctx, confirmation, schemaFP, &m.cfg, m.checkImportedRow, m.checkImportSource, m.checkImportFieldWrite,
	)
	receipt := importReceipt{IDs: make([]string, len(lines)), Report: importing.Report{
		Total: len(lines), Rows: make([]importing.Result, len(lines)), Errors: []importing.Problem{},
	}}
	if m.cfg.api {
		receipt.Access = make([]apiImportAccess, len(lines))
	}
	for i, line := range lines {
		id, status, err := writeLine(ctx, line)
		if err != nil {
			return importReceipt{}, m.cfg.importWriteError(line, err)
		}
		receipt.IDs[i] = id
		if m.cfg.api {
			receipt.Access[i] = apiImportAccess{Writes: line.writes, References: m.cfg.apiReferences(line)}
		}
		receipt.Report.Rows[i] = importing.Result{Number: line.Number, Status: status}
		switch status {
		case importCreated:
			receipt.Report.Created++
		case importUpdated:
			receipt.Report.Updated++
		case importUnchanged:
			receipt.Report.Unchanged++
		}
		importing.Progress(ctx, i+1)
	}
	if err := flush(ctx); err != nil {
		return importReceipt{}, err
	}
	return receipt, nil
}

// A later transactional hook can still change or delete a row we already
// processed. Check its identity, scope and expected revision before committing.
func (m *modelImporter) verifyImportWrites(ctx context.Context, lines []*importLine, receipt importReceipt) error {
	return m.drv.visitRows(ctx, receipt.IDs, func(i int, row any) error {
		line := lines[i]
		if row == nil || line.stored != m.cfg.storedDigestValue(reflect.Indirect(reflect.ValueOf(row))) {
			return m.cfg.importWriteError(line, importing.ErrStale)
		}
		if err := m.checkImportedRow(ctx, line, row); err != nil {
			return m.cfg.importWriteError(line, err)
		}
		expected, op := line.revision, resource.Update
		switch receipt.Report.Rows[i].Status {
		case importCreated:
			expected, op = 1, resource.Create
		case importUpdated:
			expected++
		}
		var revision int64
		if m.drv.versioned {
			revision = reflect.Indirect(reflect.ValueOf(row)).FieldByIndex(m.drv.revision.index).Int()
		}
		if revision != expected {
			return m.cfg.importWriteError(line, importing.ErrStale)
		}
		if receipt.Revisions != nil {
			receipt.Revisions[i] = revision
		}
		return m.drv.checkAccess(ctx, op, row)
	})
}

func (o *importConfig) importWriteError(line *importLine, err error) error {
	var conflict *resource.ConflictError
	var validation *resource.ValidationError
	switch {
	case errors.Is(err, rbac.ErrUnavailable), errors.Is(err, resource.ErrForbidden):
		return err
	case errors.As(err, &conflict), errors.Is(err, resource.ErrNotFound), errors.Is(err, importing.ErrStale):
		line.conflict("", "import_stale", "A matching record changed. Preview the file again.")
	case db.IsUniqueViolation(err):
		line.conflict("", "unique_conflict", "This value is already in use.")
	case errors.As(err, &validation):
		if err := o.importProblem(line, err); err != nil {
			return err
		}
		for key := range validation.Fields {
			if slices.Contains(o.unique, key) || slices.Contains(o.match, key) {
				line.Status = importConflict
				return importing.ErrStale
			}
		}
		return importing.ErrInvalid
	default:
		return err
	}
	return importing.ErrStale
}

func rejectedImport(lines []*importLine) importing.Report {
	result := importing.Report{Total: len(lines), Rows: make([]importing.Result, len(lines)), Errors: []importing.Problem{}}
	for i, line := range lines {
		status := line.Status
		if status != importInvalid && status != importConflict {
			status = "not_applied"
		}
		result.Rows[i] = importing.Result{Number: line.Number, Status: status}
		result.ErrorCount += len(line.problems)
		result.Errors = importing.AppendProblems(result.Errors, line.problems)
	}
	return result
}
