package laravelmodel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

func (o *importConfig) bindApply(typ reflect.Type, fields []binding, versioned, hasJournalHistory bool) error {
	if !o.apply && len(o.createMatches) == 0 {
		return nil
	}
	if !o.apply || !versioned || !hasJournalHistory {
		return errors.New("import writes require AllowApply, revisions and history")
	}
	columns, err := mappedColumns(typ)
	if err != nil {
		return err
	}
	for _, spec := range o.createMatches {
		c := o.columns[spec.key]
		b, ok := columns[spec.projection]
		if c == nil || c.projection == nil || c.createMatch != nil || !ok ||
			len(b.index) != 1 || b.typ != reflect.TypeFor[*string]() ||
			slices.ContainsFunc(fields, func(f binding) bool { return f.field.Column == spec.projection }) {
			return fmt.Errorf("invalid import match initializer for %q", spec.key)
		}
		c.createMatch = &b
		delete(columns, spec.projection)
	}
	o.createMatches = nil
	for _, alias := range o.aliases {
		if o.columns[alias.key].createMatch == nil {
			return fmt.Errorf("import writes require a matching model column for %q", alias.key)
		}
	}
	return nil
}

func (o *importConfig) initializeMatchValue(row reflect.Value, line *importLine) {
	for _, alias := range o.aliases {
		if b := o.columns[alias.key].createMatch; b != nil {
			value := line.keys[alias.key]
			row.FieldByIndex(b.index).Set(reflect.ValueOf(&value))
		}
	}
}

// Include each resolved key and decoded scalar before discarding the preview's
// off-screen values. The source bytes and effective mapping are bound separately.
func (o *importConfig) lineDigestFor(descriptorFields []resource.Field, line *importLine, fp resolvedFieldPolicy) [32]byte {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d:%s:%d:%s:%d:", line.Number, line.Status, len(line.id), line.id, line.revision)
	_, _ = h.Write(line.stored[:])
	if fp.restricted {
		d := fp.digest(descriptorFields)
		_, _ = fmt.Fprintf(h, "fp:%d:%s", len(d), d)
	}
	for _, key := range o.planFields {
		field := o.columns[key]
		column := field.field.Column
		if field.createMatch != nil {
			column = field.createMatch.field.Column
		}
		value := line.keys[key]
		_, _ = fmt.Fprintf(h, "%d:%s%d:%s%d:%s", len(key), key, len(column), column, len(value), value)
	}
	return [32]byte(h.Sum(nil))
}

func importDigest(lines []*importLine) [32]byte {
	h := sha256.New()
	for _, line := range lines {
		_, _ = h.Write(line.digest[:])
	}
	return [32]byte(h.Sum(nil))
}

// Compare imported columns before and after each write. A host may change
// them with raw SQL without advancing the revision. Keep NULL distinct from "".
// Projection keys are verified separately against their mapped columns.
func (o *importConfig) storedDigestValue(v reflect.Value) [32]byte {
	h := sha256.New()
	for _, key := range o.planFields {
		column := o.columns[key]
		if column.projection != nil {
			continue
		}
		field, err := v.FieldByIndexErr(column.index)
		if err != nil || !reflect.Indirect(field).IsValid() {
			_, _ = h.Write([]byte("-:"))
			continue
		}
		value := importScalar(field)
		_, _ = fmt.Fprintf(h, "%d:%s", len(value), value)
	}
	return [32]byte(h.Sum(nil))
}

func (m *modelImporter) PrepareImportApply(
	ctx context.Context,
) (func(importing.ApplyRequest) (importing.Report, error), error) {
	if !m.CanApplyImport() || !m.drv.historyEnabled(ctx) {
		return nil, resource.ErrForbidden
	}
	if err := m.authorizeImport(ctx); err != nil {
		return nil, err
	}
	return func(in importing.ApplyRequest) (importing.Report, error) {
		writer, err := m.importWriter(ctx)
		if err != nil {
			return importing.Report{}, err
		}
		confirmation, lines, err := m.parseImport(writer, in)
		if err != nil {
			return importing.Report{}, err
		}
		return m.transactImport(writer, confirmation, lines)
	}, nil
}

// ReadImportReport reauthorizes a committed import without a path to a new write.
func (m *modelImporter) ReadImportReport(ctx context.Context, in importing.ApplyRequest) (importing.Report, error) {
	if !m.CanQueueImport() || !m.CanApplyImport() || !m.drv.historyEnabled(ctx) {
		return importing.Report{}, resource.ErrForbidden
	}
	ctx, err := m.importWriter(ctx)
	if err != nil {
		return importing.Report{}, err
	}
	if err := m.authorizeImport(ctx); err != nil {
		return importing.Report{}, err
	}
	confirmation, lines, err := m.parseImport(ctx, in)
	if err != nil {
		return importing.Report{}, err
	}
	return db.TransactionValue(ctx, func(tx context.Context) (importing.Report, error) {
		saved, err := importing.ReadReceipt(tx, confirmation)
		if err != nil {
			return importing.Report{}, err
		}
		if err := m.authorizeImport(tx); err != nil {
			return importing.Report{}, err
		}
		return m.replayImport(tx, lines, saved)
	})
}

// Parse the bounded file before opening the transaction. Only the decoded
// input survives the read. No client-supplied ID, revision or operation is used.
func (m *modelImporter) parseImport(
	ctx context.Context, in importing.ApplyRequest,
) (importing.Confirmation, []*importLine, error) {
	o := &m.cfg
	if !slices.Contains(o.formats, in.Format) || in.Confirmation == "" {
		return importing.Confirmation{}, nil, importing.ErrInvalid
	}
	_, allowed, err := m.importSchemaFor(ctx)
	if err != nil {
		return importing.Confirmation{}, nil, err
	}
	var lines []*importLine
	reading := o.observer.Read()
	mapping, err := importing.Read(ctx, in.Request, o.inputFieldsFor(allowed), o.maxRows, o.maxBytes, func(row importing.Row) error {
		lines = append(lines, &importLine{Row: row})
		return nil
	})
	reading.Finish(0)
	if err != nil {
		return importing.Confirmation{}, nil, err
	}
	if !mapping.Ready {
		return importing.Confirmation{}, nil, importing.ErrInvalid
	}
	in.Mapping = mapping.Mapping
	ctx, err = m.importProofContext(ctx)
	if err != nil {
		return importing.Confirmation{}, nil, err
	}
	confirmation, err := importing.Verify(ctx, widgetProofKey(ctx, m.drv.resourceKey), in.Request, in.Confirmation)
	if err != nil {
		return importing.Confirmation{}, nil, err
	}
	return confirmation, lines, nil
}

func (m *modelImporter) importProofContext(ctx context.Context) (context.Context, error) {
	// API proofs bind the installation even on the default writer.
	if m.drv.connection == nil && !m.cfg.api {
		return ctx, nil
	}
	bound, err := importing.BindStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("resource %q: check operations.ImportMigrations on the resource connection: %w", m.drv.resourceKey, err)
	}
	return bound, nil
}

func (m *modelImporter) transactImport(
	ctx context.Context, confirmation importing.Confirmation, lines []*importLine,
) (importing.Report, error) {
	var claimed bool
	report, err := db.TransactionValue(ctx, func(tx context.Context) (importing.Report, error) {
		saved, err := importing.Claim(tx, confirmation)
		if err != nil {
			return importing.Report{}, err
		}
		if err := m.authorizeImport(tx); err != nil {
			return importing.Report{}, err
		}
		var result importing.Report
		if len(saved) == 0 {
			claimed = true
			result, err = m.commitImport(tx, confirmation, lines)
		} else {
			result, err = m.replayImport(tx, lines, saved)
		}
		if err != nil {
			return importing.Report{}, err
		}
		if len(saved) != 0 {
			importing.Progress(tx, result.Total)
		}
		if err := importing.Complete(tx, result, confirmation); err != nil {
			return importing.Report{}, err
		}
		return result, nil
	})
	if errors.Is(err, rbac.ErrUnavailable) {
		return importing.Report{}, rbac.ErrUnavailable
	}
	if errors.Is(err, resource.ErrForbidden) {
		return importing.Report{}, resource.ErrForbidden
	}
	if db.FailureOf(err) == db.Deadlock {
		err = importing.ErrStale
	}
	// An expired or no longer visible receipt might represent a successful
	// commit. Only report a rollback for a newly claimed operation.
	if claimed && (errors.Is(err, importing.ErrStale) || errors.Is(err, importing.ErrInvalid)) {
		return rejectedImport(lines), err
	}
	if err == nil && claimed && report.Created+report.Updated > 0 {
		noteWidgetCommit(ctx)
	}
	return report, err
}

// Only the receipt contains internal record IDs. Use them to check the
// original operation against the current caller's scope on each replay.
type importReceipt struct {
	Report    importing.Report  `json:"report"`
	IDs       []string          `json:"ids"`
	Revisions []int64           `json:"revisions,omitempty"`
	Access    []apiImportAccess `json:"access,omitempty"`
}

func (m *modelImporter) commitImport(
	ctx context.Context, confirmation importing.Confirmation, lines []*importLine,
) (importing.Report, error) {
	schemaFP, allowed, err := m.importSchemaFor(ctx)
	if err != nil {
		return importing.Report{}, err
	}
	if err := m.checkImportPlanFor(ctx, lines, confirmation, allowed, schemaFP); err != nil {
		return importing.Report{}, err
	}
	// Waiting for catalogue and relation locks can exhaust the original preview window.
	if !confirmation.CanStartWrite(ctx) {
		return importing.Report{}, importing.ErrStale
	}
	writing := m.cfg.observer.Write()
	receipt, err := m.writeImportFor(ctx, lines, confirmation, schemaFP)
	writing.Finish(0)
	if err != nil {
		return importing.Report{}, err
	}
	// A transactional writer can change a previously resolved lookup itself.
	if err := m.cfg.lockImportRelationsFor(ctx, lines, allowed); err != nil {
		return importing.Report{}, err
	}
	if WidgetIdentity(ctx, m.drv.resourceKey) != "" {
		receipt.Revisions = make([]int64, len(lines))
	}
	if err := m.verifyImportWrites(withoutWidget(ctx), lines, receipt); err != nil {
		return importing.Report{}, err
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return importing.Report{}, err
	}
	if err := importing.Finish(ctx, confirmation, data); err != nil {
		return importing.Report{}, err
	}
	if err := m.cfg.observer.Committed(ctx, receipt.Report.Created+receipt.Report.Updated); err != nil {
		return importing.Report{}, err
	}
	return receipt.Report, ctx.Err()
}

func (m *modelImporter) checkImportPlanFor(
	ctx context.Context, lines []*importLine, confirmation importing.Confirmation, allowed []string, schemaFP resolvedFieldPolicy,
) error {
	o := &m.cfg
	seen := o.newSeen()
	for batch := range slices.Chunk(lines, importBatchSize) {
		if _, err := m.measureImportBatchFor(ctx, batch, seen, allowed, schemaFP); err != nil {
			return err
		}
	}
	if err := m.finishImportChecks(ctx, seen, lines); err != nil {
		return err
	}
	for _, line := range lines {
		if slices.ContainsFunc(line.problems, func(p importing.Problem) bool { return p.Code == "operation_denied" }) {
			return resource.ErrForbidden
		}
	}
	if !confirmation.MatchesPlan(importDigest(lines)) ||
		slices.ContainsFunc(lines, func(l *importLine) bool { return len(l.problems) > 0 }) {
		return importing.ErrStale
	}
	if err := o.lockImportRelationsFor(ctx, lines, allowed); err != nil {
		return err
	}
	ordered := slices.Clone(lines)
	slices.SortFunc(ordered, compareImportIDs)
	for _, line := range ordered {
		if line.id == "" {
			continue
		}
		if err := m.checkLockedImportFor(ctx, line, schemaFP); err != nil {
			return o.importWriteError(line, err)
		}
	}
	return nil
}

func (m *modelImporter) replayImport(ctx context.Context, lines []*importLine, data []byte) (importing.Report, error) {
	var receipt importReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return importing.Report{}, err
	}
	widget := WidgetIdentity(ctx, m.drv.resourceKey) != ""
	if widget && len(receipt.Revisions) != len(lines) || len(lines) != len(receipt.IDs) || len(lines) != len(receipt.Report.Rows) ||
		m.cfg.api && len(lines) != len(receipt.Access) {
		return importing.Report{}, importing.ErrStale
	}
	schemaFP, allowed, err := m.importSchemaFor(ctx)
	if err != nil {
		return importing.Report{}, err
	}
	for batch := range slices.Chunk(lines, importBatchSize) {
		if err := m.cfg.decodeBatchFor(ctx, batch, allowed); err != nil {
			return importing.Report{}, err
		}
	}
	// These IDs come from the committed receipt. A write may have moved
	// them outside the widget, but resource access must still hold.
	err = m.drv.visitRows(withoutWidget(ctx), receipt.IDs, func(i int, row any) error {
		if len(lines[i].problems) != 0 {
			return resource.ErrForbidden
		}
		if row == nil {
			return importing.ErrStale
		}
		created := receipt.Report.Rows[i].Status == importCreated
		if err := m.authorizeReplayRow(ctx, lines[i], row, schemaFP, created, receipt.Access, i); err != nil {
			return err
		}
		if widget && reflect.Indirect(reflect.ValueOf(row)).FieldByIndex(m.drv.revision.index).Int() != receipt.Revisions[i] {
			return importing.ErrStale
		}
		if created {
			if err := m.drv.authorizeOp(ctx, resource.Create); err != nil {
				return err
			}
			return m.drv.checkAccess(ctx, resource.Create, row)
		}
		return m.drv.authorizeRow(ctx, resource.Update, row)
	})
	if err != nil {
		return importing.Report{}, err
	}
	return receipt.Report, nil
}

func (m *modelImporter) authorizeReplayRow(
	ctx context.Context, line *importLine, row any, schemaFP resolvedFieldPolicy, created bool, access []apiImportAccess, i int,
) error {
	// The API driver already calls host row policies in checkImportedRow.
	// The panel driver checks the permission grant there, so also ask the host.
	if !m.cfg.api {
		if err := m.drv.authorizeRow(ctx, resource.List, row); err != nil {
			return err
		}
	}
	if err := m.checkImportedRow(ctx, line, row); err != nil {
		return err
	}
	if (created && !m.cfg.create) || (!created && !m.cfg.update) {
		return resource.ErrForbidden
	}
	fp, err := m.drv.recordPolicy(ctx, schemaFP, row)
	if err != nil {
		return err
	}
	// The receipt concerns only these committed rows. Recheck their unique
	// fields, including derived values, without repeating the candidate search.
	for _, key := range m.cfg.unique {
		if !fp.canRead(m.cfg.columns[key].field) {
			return resource.ErrForbidden
		}
	}
	if created {
		if err := m.checkImportFieldWrite(resource.Create, nil, line.values, fp); err != nil {
			return err
		}
	} else if !m.cfg.canCompareInputs(line.values, fp) {
		return resource.ErrForbidden
	}
	if m.cfg.api {
		return m.authorizeAPIReceipt(line, fp, created, access[i])
	}
	return nil
}
