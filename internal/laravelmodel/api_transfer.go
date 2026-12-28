package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/gratiflow/flint-go/resource"
)

// APIImport narrows a copy of the compiled importer, including its mapping
// suggestions, before validation or any transaction. Never mutate the model
// shared by another caller, a different publication or a mounted panel.
func (s *store[T]) APIImport(fields []string, apply bool) (Importable, error) {
	if s.importer == nil || apply && !s.CanApplyImport() {
		return nil, errors.New("resource does not support this import operation")
	}
	m := *s.importer
	if err := m.cfg.validateAPIInputs(fields); err != nil {
		return nil, err
	}
	m.cfg.fields, m.cfg.apply, m.cfg.api = slices.Clone(fields), apply, true
	// The normal import pipeline calls checkAccess on matches, locked
	// records, write candidates and replayed receipts. Include the host's
	// row policies there, even for a standalone host without RBAC.
	m.drv.checkAccess = s.authorizeImportRow
	return &m, nil
}

func (o *importConfig) validateAPIInputs(keys []string) error {
	for _, key := range keys {
		if !slices.Contains(o.fields, key) {
			return fmt.Errorf("invalid import field %q", key)
		}
		c := o.columns[key]
		if c.decimalMoney && c.field.CurrencyColumn != "" && !slices.Contains(keys, c.field.CurrencyColumn) {
			return fmt.Errorf("missing currency field for %q", key)
		}
	}
	for _, key := range o.fields {
		if !slices.Contains(keys, key) && (slices.Contains(o.match, key) || o.create && o.columns[key].field.Required) {
			return fmt.Errorf("missing required import field %q", key)
		}
	}
	return nil
}

func (s *store[T]) authorizeImportRow(ctx context.Context, op resource.Operation, raw any) error {
	row, err := asRowPtr[T](raw)
	if err != nil {
		return err
	}
	if err = s.authorize(ctx, op, row); err != nil || op != resource.Import {
		return err
	}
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

// Remember only the names of imported changes while the original row is
// available. Comparing against the committed row on replay would drop the
// very edits we must reauthorize. Read-only match keys remain valid inputs.
func (m *modelImporter) apiImportWrites(line *importLine, original any) []string {
	values := line.values
	if original != nil {
		values = maps.Clone(values)
		m.drv.dropUnchanged(original, values)
	}
	keys := make([]string, 0, len(values))
	for _, key := range m.cfg.fields {
		col := m.cfg.columns[key]
		_, supplied := line.Values[key]
		_, changed := values[col.field.Column]
		if supplied && changed && col.projection == nil {
			keys = append(keys, key)
		}
	}
	return keys
}

// An authorized label may be reassigned to another record after commit.
// Keep the resolved resource and ID private, independent of the input text.
type apiImportAccess struct {
	Writes     []string          `json:"writes"`
	References map[string]string `json:"references,omitempty"`
}

func (o *importConfig) apiReferences(line *importLine) map[string]string {
	refs := make(map[string]string, len(o.relations))
	for _, spec := range o.relations {
		if id := line.keys[spec.key]; id != "" {
			refs[spec.key] = spec.target + "/" + id
		}
	}
	return refs
}

func (m *modelImporter) authorizeAPIReceipt(
	ctx context.Context, row any, line *importLine, schemaFP resolvedFieldPolicy, created bool, saved apiImportAccess,
) error {
	if saved.Writes == nil || !maps.Equal(saved.References, m.cfg.apiReferences(line)) {
		return resource.ErrForbidden
	}
	fp, err := m.drv.recordPolicy(ctx, schemaFP, row)
	if err != nil {
		return err
	}
	op := resource.Update
	if created {
		op = resource.Create
	}
	for _, key := range saved.Writes {
		if !slices.Contains(m.cfg.fields, key) || !fp.canWrite(m.cfg.columns[key].field, op) {
			return resource.ErrForbidden
		}
	}
	return nil
}

// APIExport retains the native scope, cursor, byte budget and encoder. As
// with REST lists, a row denial invalidates the complete projection.
func (s *store[T]) APIExport(fields []string) (Exportable, error) {
	if s.exporter == nil {
		return nil, errors.New("resource does not support export")
	}
	out, exporter := *s, *s.exporter
	projection, err := exporter.cfg.projectionFor(ExportSelection{Fields: fields}, resolvedFieldPolicy{}, s.validBatchID)
	if err != nil {
		return nil, err
	}
	exporter.cfg.keys, exporter.cfg.columns = projection.keys, projection.columns
	exporter.drv.recordPolicy = func(ctx context.Context, fp resolvedFieldPolicy, raw any) (resolvedFieldPolicy, error) {
		row, err := asRowPtr[T](raw)
		if err != nil {
			return resolvedFieldPolicy{}, err
		}
		for _, op := range []resource.Operation{resource.List, resource.Export} {
			if err := s.authorize(ctx, op, row); err != nil {
				return resolvedFieldPolicy{}, err
			}
		}
		rowFP, err := s.recordFieldPolicy(ctx, fp, *row)
		if err != nil {
			return resolvedFieldPolicy{}, err
		}
		if !slices.ContainsFunc(projection.columns, func(b binding) bool { return rowFP.canRead(b.field) }) {
			return resolvedFieldPolicy{}, resource.ErrForbidden
		}
		return rowFP, nil
	}
	out.exporter = &exporter
	return &out, nil
}
