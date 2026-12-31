package laravelmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	importBatchSize  = 64
	importQueryLimit = 2048
	importConflict   = "conflict"
	importInvalid    = "invalid"
)

type importLine struct {
	importing.Row
	problems   []importing.Problem
	values     db.Values
	inputs     db.Values
	postUpdate db.Values
	keys       map[string]string
	candidate  any
	writes     []string
	id         string
	revision   int64
	digest     [32]byte
	stored     [32]byte
}

func (l *importLine) problem(field, code, message string) *importing.Problem {
	l.problems = append(l.problems, importing.Problem{Number: l.Number, Field: field, Code: code, Message: message})
	if l.Status != importConflict {
		l.Status = importInvalid
	}
	return &l.problems[len(l.problems)-1]
}

func (l *importLine) conflict(field, code, message string) {
	l.Status = importConflict
	l.problem(field, code, message)
}

// Keep the first occurrence until EOF so a duplicate in a later batch
// invalidates both rows. Only the displayed sample retains its cell values.
type importSeen struct {
	matches importValues
	nulls   importValues
	unique  map[string]importValues
	checks  []uniqueCheck
}

type importValues map[string]*importLine

func (seen importValues) track(id, field, code, message string, line *importLine) {
	first, exists := seen[id]
	if !exists {
		seen[id] = line
		return
	}
	if first != nil {
		first.conflict(field, code, message)
		seen[id] = nil
	}
	line.conflict(field, code, message)
}

func (m *modelImporter) previewImportFor(
	ctx context.Context, req importing.Request, fields []importing.Field, allowed []string, schemaFP resolvedFieldPolicy,
) (importing.Preview, error) {
	o := &m.cfg
	seen := o.newSeen()
	var lines []*importLine
	start := 0
	var validating time.Duration
	flush := func() error {
		batch := lines[start:]
		if len(batch) == 0 {
			return nil
		}
		elapsed, err := m.measureImportBatchFor(ctx, batch, seen, allowed, schemaFP)
		validating += elapsed
		if err != nil {
			return err
		}
		for i, line := range batch {
			line.values, line.keys, line.candidate, line.inputs = nil, nil, nil, nil
			line.writes = nil
			if start+i >= 50 {
				line.Values = nil
			}
		}
		start = len(lines)
		importing.Progress(ctx, start)
		return ctx.Err()
	}
	reading := o.observer.Read()
	result, err := importing.Read(ctx, req, fields, o.maxRows, o.maxBytes, func(row importing.Row) error {
		lines = append(lines, &importLine{Row: row})
		if len(lines)-start == importBatchSize {
			return flush()
		}
		return nil
	})
	reading.Finish(validating)
	if err != nil {
		return importing.Preview{}, err
	}
	if err := flush(); err != nil {
		return importing.Preview{}, err
	}
	if err := m.finishImportChecks(ctx, seen, lines); err != nil {
		return importing.Preview{}, err
	}
	for _, line := range lines {
		result.Add(line.Row, line.problems)
	}
	if err := ctx.Err(); err != nil {
		return importing.Preview{}, err
	}
	if o.apply && result.Ready && result.ErrorCount == 0 && m.drv.historyEnabled(ctx) {
		ctx, err = m.importProofContext(ctx)
		if err != nil {
			return importing.Preview{}, err
		}
		req.Mapping = result.Mapping
		result.Confirmation, err = importing.Sign(ctx, widgetProofKey(ctx, m.drv.resourceKey), req, importDigest(lines))
		if err != nil {
			return importing.Preview{}, err
		}
	}
	return result, nil
}

func (o *importConfig) newSeen() importSeen {
	seen := importSeen{matches: make(importValues), nulls: make(importValues), unique: make(map[string]importValues, len(o.unique))}
	for _, key := range o.unique {
		seen.unique[key] = make(importValues)
		seen.checks = append(seen.checks, uniqueCheck{column: o.columns[key]})
	}
	return seen
}

func (m *modelImporter) measureImportBatchFor(
	ctx context.Context, batch []*importLine, seen importSeen, allowed []string, schemaFP resolvedFieldPolicy,
) (time.Duration, error) {
	validation := m.cfg.observer.Validate()
	err := m.checkImportBatchFor(ctx, batch, seen, allowed, schemaFP)
	return validation.Finish(0), err
}

func (m *modelImporter) checkImportBatchFor(
	ctx context.Context, batch []*importLine, seen importSeen, allowed []string, schemaFP resolvedFieldPolicy,
) error {
	o := &m.cfg
	if err := o.decodeBatchFor(ctx, batch, allowed); err != nil {
		return err
	}
	matches, err := m.drv.matchBatch(ctx, o, batch)
	if err != nil {
		return err
	}
	for i, line := range batch {
		if line.Status == "" {
			if err := m.checkImportCandidateFor(ctx, line, matches[i], schemaFP); err != nil {
				return err
			}
		}
	}
	// Keep only scalar candidates before preview releases this batch.
	if len(seen.checks) != 0 {
		seen.collectUnique(batch, matches, m.drv.key)
	}
	// A duplicate must not suppress the row's own validation errors. Run
	// these checks last so diagnostics do not depend on batch boundaries.
	for _, line := range batch {
		o.trackDuplicates(line, seen)
		line.postUpdate = nil
	}
	return nil
}

func (o *importConfig) decodeBatchFor(ctx context.Context, batch []*importLine, allowed []string) error {
	relations := make(map[string]map[string]string, len(o.relations))
	for _, spec := range o.relations {
		if !slices.Contains(allowed, spec.key) {
			continue
		}
		names := make([]string, 0, len(batch))
		for _, line := range batch {
			name := line.Values[spec.key]
			if strings.TrimSpace(name) != "" && !strings.ContainsRune(name, 0) {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			continue
		}
		resolved, err := o.columns[spec.key].resolve(ctx, names, false)
		if err != nil {
			return err
		}
		relations[spec.key] = resolved
	}
	for _, line := range batch {
		o.decodeLineFor(line, relations, allowed)
	}
	return nil
}

func (o *importConfig) decodeLineFor(line *importLine, relations map[string]map[string]string, allowed []string) {
	line.values = make(db.Values)
	line.keys = make(map[string]string, len(allowed))
	for _, key := range allowed {
		if !o.columns[key].decimalMoney {
			o.columns[key].decodeValue(line, line.Values[key], relations[key])
		}
	}
	for _, key := range allowed {
		if o.columns[key].decimalMoney {
			o.columns[key].decodeValue(line, line.Values[key], relations[key])
		}
	}
}

func (o *importConfig) deriveSlugsFor(line *importLine, fp resolvedFieldPolicy) {
	for _, plan := range o.derivedSlugs {
		column := o.columns[plan.target.field.Key]
		if !fp.canCreate(column.field) {
			continue
		}
		value := plan.firstSuggestion(func(source binding) string {
			if !fp.canCreate(source.field) {
				return ""
			}
			return line.keys[source.field.Key]
		})
		if value != "" || column.field.Required {
			column.decodeValue(line, value, nil)
		}
	}
}

func (c *importColumn) decodeValue(line *importLine, raw string, relations map[string]string) {
	if c.projection != nil {
		raw = strings.TrimSpace(raw)
	}
	switch {
	case strings.TrimSpace(raw) == "":
		line.problem(c.key, "field_required", "This field is required.")
	case c.maxChars > 0 && utf8.RuneCountInString(raw) > c.maxChars:
		problem := line.problem(c.key, "import_max_length", fmt.Sprintf("Use at most %d characters.", c.maxChars))
		problem.Params = map[string]int{"limit": c.maxChars}
	case strings.ContainsRune(raw, 0):
		line.problem(c.key, "invalid_value", "Provide a valid value.")
	case c.projection != nil:
		line.keys[c.key] = raw
	case c.relation && relations[raw] == "":
		line.problem(c.key, "unavailable_relation", "No available record matches this value.")
	default:
		if c.relation {
			raw = relations[raw]
		}
		c.decodeImport(line, raw)
	}
}

func (o *importConfig) trackDuplicates(line *importLine, seen importSeen) {
	if id := importKey(o.match, line.keys); id != "" {
		seen.matches.track(id, o.match[len(o.match)-1], "duplicate_key", "The file repeats this match key.", line)
	}
	for _, key := range o.unique {
		value, ok := line.uniqueValue(o.columns[key])
		if !ok {
			continue
		}
		if value == nil {
			seen.nulls.track(key, key, "duplicate_value", duplicateValueMessage, line)
		} else {
			seen.unique[key].track(importScalar(reflect.ValueOf(value)), key, "duplicate_value", duplicateValueMessage, line)
		}
	}
}

func (c *importColumn) decodeImport(line *importLine, raw string) {
	if c.decimalMoney && c.field.Kind == resource.Integer {
		code := c.field.Currency
		if c.field.CurrencyColumn != "" {
			code = line.keys[c.field.CurrencyColumn]
			if !validCurrencyCode(code) {
				line.problem(c.key, "invalid_value", "Provide a valid currency code for this decimal amount.")
				return
			}
		}
		exp := currencyExponent(code)
		minor, ok := parseDecimalMinorUnits(raw, exp)
		if !ok {
			line.problem(c.key, "invalid_value", "Provide a valid decimal amount.")
			return
		}
		raw = strconv.FormatInt(minor, 10)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		line.problem(c.key, "invalid_value", "Provide a valid value.")
		return
	}
	if c.field.Kind == resource.Boolean {
		encoded = []byte(raw)
		if raw != "true" && raw != "false" {
			line.problem(c.key, "invalid_value", "Provide a valid boolean value.")
			return
		}
	}
	// Import fields are writable for every enabled operation and exclude
	// operation-dependent decoders (uploads and rich text).
	value, problem := c.decode(encoded, true, resource.Create)
	if problem.code != "" {
		line.problem(c.key, "invalid_value", problem.message)
		return
	}
	line.values[c.field.Column] = value
	line.keys[c.key] = importScalar(reflect.ValueOf(value))
}

// Length prefixes distinguish arbitrary combinations of user-provided text.
func importKey(fields []string, values map[string]string) string {
	var out strings.Builder
	for _, key := range fields {
		v := values[key]
		if v == "" {
			return ""
		}
		_, _ = fmt.Fprintf(&out, "%d:%s", len(v), v)
	}
	return out.String()
}

func (m *modelImporter) checkImportCandidateFor(
	ctx context.Context, l *importLine, matched []any, schemaFP resolvedFieldPolicy,
) error {
	o := &m.cfg
	for _, candidate := range matched {
		for _, permission := range []resource.Operation{resource.List, resource.Import} {
			if err := m.drv.checkAccess(ctx, permission, candidate); err != nil {
				return o.importProblem(l, err)
			}
		}
	}
	field := o.match[len(o.match)-1]
	if len(matched) > 1 {
		l.conflict(field, "ambiguous_match", "More than one record matches this key.")
		return nil
	}
	var existing any
	op := resource.Create
	if len(matched) == 1 {
		existing, op = matched[0], resource.Update
		trashed, err := m.prepareMatchedImportLine(l, existing, field)
		if err != nil || trashed {
			return err
		}
	}
	if op == resource.Create {
		o.deriveSlugsFor(l, schemaFP)
		if l.Status != "" {
			return nil
		}
	}
	if err := m.drv.validateLine(ctx, op, existing, l, o, schemaFP, m.checkImportFieldWrite); err != nil {
		return o.importProblem(l, err)
	}
	l.Status = string(op)
	if o.apply {
		l.digest = o.lineDigestFor(m.drv.descriptorFields, l, schemaFP)
		if o.api {
			l.writes = m.apiImportWrites(l, existing)
		}
	}
	return nil
}

func (m *modelImporter) prepareMatchedImportLine(l *importLine, existing any, field string) (bool, error) {
	if m.cfg.apply {
		rv := reflect.ValueOf(existing)
		id, err := recordID(m.drv.key, m.drv.resourceKey, rv)
		if err != nil {
			return false, err
		}
		l.id = id
		if m.drv.versioned {
			l.revision = rv.FieldByIndex(m.drv.revision.index).Int()
		}
		l.stored = m.cfg.storedDigestValue(rv)
	}
	if m.drv.isTrashed(existing) {
		l.conflict(field, "trashed_match", "A matching record is in the trash.")
		return true, nil
	}
	return false, nil
}

func (m *modelImporter) checkImportFieldWrite(
	op resource.Operation, original any, changes db.Values, fp resolvedFieldPolicy,
) error {
	if op == resource.Update && original != nil && !m.cfg.canCompareInputs(changes, fp) {
		return resource.ErrForbidden
	}
	if !fp.restricted {
		return nil
	}
	effective := changes
	if op == resource.Update && original != nil {
		effective = maps.Clone(changes)
		m.drv.dropUnchanged(original, effective)
	}
	for col := range effective {
		if !columnWritableFor(m.drv.fields, col, op, fp) {
			return resource.ErrForbidden
		}
	}
	return nil
}

// A match or unchanged count reveals equality with the stored value. Check
// visibility before removing equal values, including on a receipt replay.
// A readable, unchanged field need not be writable.
func (o *importConfig) canCompareInputs(values db.Values, fp resolvedFieldPolicy) bool {
	for _, key := range o.fields {
		f := o.columns[key].field
		if _, submitted := values[f.Column]; submitted && !fp.canRead(f) {
			return false
		}
	}
	return true
}

func columnWritableFor(fields []binding, column string, op resource.Operation, fp resolvedFieldPolicy) bool {
	matched := false
	for _, b := range fields {
		if b.field.Column == column && b.writable(op) {
			matched = true
			if fp.canWrite(b.field, op) {
				return true
			}
		}
	}
	return !matched
}

func (o *importConfig) importProblem(l *importLine, err error) error {
	if errors.Is(err, rbac.ErrUnavailable) {
		return err
	}
	if importDenied(err) {
		l.problem("", "operation_denied", "This operation is unavailable.")
		return nil
	}
	var validation *resource.ValidationError
	if !errors.As(err, &validation) {
		return err
	}
	if len(validation.Fields) == 0 {
		l.problem("", "validation_failed", "Check the submitted values.")
	}
	for _, key := range slices.Sorted(maps.Keys(validation.Fields)) {
		if o.columns[key] == nil {
			l.problem("", "validation_failed", "Check the submitted values.")
			continue
		}
		l.problem(key, "validation_failed", validation.Fields[key])
	}
	return nil
}
