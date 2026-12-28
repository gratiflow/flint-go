package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"go.laravel.com/model"
	"golang.org/x/text/currency"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
)

const maxReadPage = 100

// ReadSpec is an explicit ceiling for external operations. A nil field list
// disables that operation. No model registration grants access by default.
type ReadSpec struct {
	DirectCreate  []string `json:"directCreate,omitempty"`
	DirectUpdate  []string `json:"directUpdate,omitempty"`
	BulkUpdate    []string `json:"bulkUpdate,omitempty"`
	QueueUpdate   []string `json:"queueUpdate,omitempty"`
	Summary       []string `json:"summary,omitempty"`
	Key           string   `json:"key"`
	List          []string `json:"list,omitempty"`
	Detail        []string `json:"detail,omitempty"`
	ProposeCreate []string `json:"proposeCreate,omitempty"`
	ProposeUpdate []string `json:"proposeUpdate,omitempty"`
	Filters       []string `json:"filters,omitempty"`
	Sorts         []string `json:"sorts,omitempty"`
	PageSize      int      `json:"pageSize,omitempty"`
}

// ReadField describes one visible scalar or a permitted input filter.
// Choice keys are filter inputs. Select fields return display labels.
type ReadField struct {
	Key            string            `json:"key"`
	Label          string            `json:"label"`
	Kind           string            `json:"kind"`
	Currency       string            `json:"currency,omitempty"`
	MinorUnits     bool              `json:"minorUnits,omitempty"`
	FractionDigits *int              `json:"fractionDigits,omitempty"`
	Target         string            `json:"target,omitempty"`
	Nullable       bool              `json:"nullable,omitempty"`
	Choices        []resource.Choice `json:"choices,omitempty"`
}

// ReadCatalog only includes capabilities enabled for the caller.
type ReadCatalog struct {
	DirectCreate  []string    `json:"directCreate,omitempty"`
	DirectUpdate  []string    `json:"directUpdate,omitempty"`
	BulkUpdate    []string    `json:"bulkUpdate,omitempty"`
	QueueUpdate   []string    `json:"queueUpdate,omitempty"`
	Summary       []ReadField `json:"summary,omitempty"`
	Key           string      `json:"key"`
	Title         string      `json:"title"`
	List          []ReadField `json:"list,omitempty"`
	Detail        []ReadField `json:"detail,omitempty"`
	ProposeCreate []ReadField `json:"proposeCreate,omitempty"`
	ProposeUpdate []ReadField `json:"proposeUpdate,omitempty"`
	Filters       []ReadField `json:"filters,omitempty"`
	Sorts         []string    `json:"sorts,omitempty"`
	PageSize      int         `json:"pageSize,omitempty"`
}

// ReadPage contains no navigation URLs, editor data or action descriptors.
type ReadPage struct {
	Items    []map[string]any `json:"items"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
	HasNext  bool             `json:"hasNext"`
}

// ReadPlan binds an immutable read ceiling to a registered model. Authorize
// guards catalog visibility. List and Read enforce their own policy checks.
type ReadPlan interface {
	Catalog() ReadCatalog
	Authorize(ctx context.Context) error
	List(ctx context.Context, query resource.Query) (ReadPage, error)
	Read(ctx context.Context, id string) (map[string]any, error)
}

type readProjectionMeta struct {
	key      binding
	desc     resource.Descriptor
	list     []binding
	sums     []binding
	detail   []binding
	filters  []ReadField
	sorts    []string
	pageSize int
}

type readProjection[T any] struct {
	authorizeRows    bool
	trashedRevisions *[]string
	store            *store[T]
	meta             readProjectionMeta
}

// CompileRead validates an external read against the original bindings.
// Public descriptors omit the formatters and types needed for this check.
func CompileRead(source Compiled, spec ReadSpec) (ReadPlan, error) {
	reader, ok := source.(interface {
		compileRead(spec ReadSpec) (ReadPlan, error)
	})
	if !ok {
		return nil, fmt.Errorf("unknown read resource %q", spec.Key)
	}
	return reader.compileRead(spec)
}

func (s *store[T]) compileRead(spec ReadSpec) (ReadPlan, error) {
	plan, err := s.compileReadProjection(spec)
	if err != nil {
		return nil, err
	}
	if plan.meta.pageSize > 25 {
		return nil, errors.New("unsupported read pagination")
	}
	return plan, nil
}

func (s *store[T]) compileReadProjection(spec ReadSpec) (*readProjection[T], error) {
	filterDescs := make([]resource.Filter, len(s.filters))
	for i, f := range s.filters {
		filterDescs[i] = f.descriptor
	}
	meta, err := compileReadMeta(spec, s.descriptor, s.key, s.fields, s.reservedModelColumns(), s.pagination, filterDescs)
	if err != nil {
		return nil, err
	}
	return &readProjection[T]{store: s.scalarReadStore(), meta: meta}, nil
}

func compileReadMeta(
	spec ReadSpec, desc resource.Descriptor, key binding, fields []binding,
	reserved map[string]bool, paging datagrid.Pagination, filters []resource.Filter,
) (readProjectionMeta, error) {
	if spec.Key != desc.Key || spec.List == nil && spec.Detail == nil {
		return readProjectionMeta{}, fmt.Errorf("resource %q requires an explicit read projection", spec.Key)
	}
	available := make(map[string]binding, len(fields))
	for _, b := range fields {
		// A dynamic select gets its labels from a draft-only callback. Its
		// stored choice key is not a display value for an external reader.
		// A select on the primary key also conflicts with returning exact IDs.
		if b.field.Kind == resource.Select && (b.choices == nil || b.field.Column == key.field.Column) {
			continue
		}
		if !reserved[b.field.Column] && b.readablePrimitive() && b.field.Kind != resource.MultiSelect {
			available[b.field.Key] = b
		}
	}
	list, err := readBindings(available, spec.List, false)
	if err != nil {
		return readProjectionMeta{}, err
	}
	detail, err := readBindings(available, spec.Detail, true)
	if err != nil {
		return readProjectionMeta{}, err
	}
	meta := readProjectionMeta{key: key, desc: desc, list: list, detail: detail}
	if err := meta.compileSummary(spec, available); err != nil {
		return readProjectionMeta{}, err
	}
	if err := meta.compileQuery(spec, available, paging, filters, fields); err != nil {
		return readProjectionMeta{}, err
	}
	return meta, nil
}

// Skip automatic panel preloads, which can include entire child collections.
// Preserve the host's Scope and any relations a row scope resolver may inspect.
// Only the copy loses presentation bindings. Other users of the store keep them.
func (s *store[T]) scalarReadStore() *store[T] {
	if s.options.AccessScopes != nil || s.hasRecordFieldPolicy() || len(s.relations)+len(s.projectedRelations)+len(s.managers) == 0 {
		return s
	}
	scalar := *s
	scalar.relations, scalar.projectedRelations, scalar.managers = nil, nil, nil
	return &scalar
}

func readBindings(available map[string]binding, keys []string, detail bool) ([]binding, error) {
	if keys != nil && len(keys) == 0 {
		return nil, errors.New("an enabled read operation requires fields")
	}
	fields := make([]binding, 0, len(keys))
	for i, key := range keys {
		b, ok := available[key]
		if !ok || slices.Contains(keys[:i], key) || detail && b.field.HideOnDetail || !detail && b.field.HideOnIndex {
			return nil, fmt.Errorf("invalid or duplicate read field %q", key)
		}
		fields = append(fields, b)
	}
	return fields, nil
}

func (m *readProjectionMeta) compileQuery(
	spec ReadSpec, available map[string]binding, paging datagrid.Pagination, filters []resource.Filter, fields []binding,
) error {
	if len(m.list) == 0 {
		if spec.PageSize != 0 || spec.Filters != nil || spec.Sorts != nil {
			return errors.New("read query options require list fields")
		}
		return nil
	}
	_, size, err := paging.Resolve(1, spec.PageSize, "")
	if err != nil || paging.Strategy == datagrid.Cursor {
		return errors.New("unsupported read pagination")
	}
	m.pageSize = size
	for i, key := range spec.Sorts {
		if !slices.Contains(spec.List, key) || !available[key].field.Sortable || slices.Contains(spec.Sorts[:i], key) {
			return fmt.Errorf("invalid or duplicate read sort %q", key)
		}
	}
	m.sorts = slices.Clone(spec.Sorts)
	for i, key := range spec.Filters {
		if slices.Contains(spec.Filters[:i], key) || !slices.Contains(spec.List, key) && !slices.Contains(spec.Detail, key) {
			return fmt.Errorf("invalid or duplicate read filter %q", key)
		}
		filter, err := readFilterFrom(filters, fields, available[key])
		if err != nil {
			return err
		}
		m.filters = append(m.filters, filter)
	}
	return nil
}

func readFilterFrom(filters []resource.Filter, fields []binding, b binding) (ReadField, error) {
	for _, f := range filters {
		if f.Key != b.field.Key || f.Key == trashKey || f.Kind == resource.Search || f.Key == resource.Search {
			continue
		}
		// A named field toggle may reuse the public key of another field.
		// Matching that key alone would allow filtering an undisclosed value.
		if f.Kind == resource.Toggle && slices.ContainsFunc(fields, func(other binding) bool {
			return other.field.ToggleFilter.Key == f.Key && other.field.Key != f.Key
		}) {
			continue
		}
		field := ReadField{Key: f.Key, Kind: f.Kind, Label: f.Label}
		// A typed scope can take a boolean or number even when the displayed
		// field with the same key has string choices.
		if f.Kind == resource.Text || f.Kind == resource.Select {
			field.Choices = b.field.Options
		}
		return field, nil
	}
	return ReadField{}, fmt.Errorf("unknown or unavailable read filter %q", b.field.Key)
}

func readFields(fields []binding) []ReadField {
	out := make([]ReadField, 0, len(fields))
	for _, b := range fields {
		out = append(out, b.readField())
	}
	return out
}

func (b binding) readField() ReadField {
	f := b.field
	field := ReadField{
		Key: f.Key, Label: f.Label, Kind: f.Kind, Nullable: f.Nullable || f.Kind == resource.Select,
		Currency: f.Currency, MinorUnits: f.Currency != "",
	}
	if f.Currency != "" {
		if unit, err := currency.ParseISO(f.Currency); err == nil {
			digits, _ := currency.Standard.Rounding(unit)
			field.FractionDigits = &digits
		}
	}
	return field
}

// ReadCatalogFor returns the catalog narrowed by the caller's dynamic field policy.
func ReadCatalogFor(ctx context.Context, plan ReadPlan) (ReadCatalog, error) {
	if scoped, ok := plan.(interface {
		catalogFor(ctx context.Context) (ReadCatalog, error)
	}); ok {
		return scoped.catalogFor(ctx)
	}
	return plan.Catalog(), nil
}

func (p *readProjection[T]) Catalog() ReadCatalog {
	return p.meta.catalogForPolicy(resolvedFieldPolicy{})
}

func (p *readProjection[T]) catalogFor(ctx context.Context) (ReadCatalog, error) {
	fp, err := p.store.schemaFieldPolicy(ctx)
	if err != nil {
		return ReadCatalog{}, err
	}
	return p.meta.catalogForPolicy(fp), nil
}

func (m *readProjectionMeta) catalogForPolicy(fp resolvedFieldPolicy) ReadCatalog {
	list := filterReadableBindings(m.list, fp)
	detail := filterReadableBindings(m.detail, fp)
	var sums []binding
	var sorts []string
	var filters []ReadField
	if len(list) > 0 {
		sums = filterReadableBindings(m.sums, fp)
		sorts = m.sortsFor(fp)
		filters = m.filtersFor(fp)
	}
	return ReadCatalog{
		Key: m.desc.Key, Title: m.desc.Title,
		Summary: readFields(sums), List: readFields(list), Detail: readFields(detail), Filters: filters,
		Sorts: sorts, PageSize: m.pageSize,
	}
}

func filterReadableBindings(fields []binding, fp resolvedFieldPolicy) []binding {
	if !fp.restricted {
		return fields
	}
	out := make([]binding, 0, len(fields))
	for _, b := range fields {
		if fp.canRead(b.field) {
			out = append(out, b)
		}
	}
	return out
}

func (m *readProjectionMeta) sortsFor(fp resolvedFieldPolicy) []string {
	if !fp.restricted {
		return slices.Clone(m.sorts)
	}
	out := make([]string, 0, len(m.sorts))
	for _, key := range m.sorts {
		if f, ok := descriptorFieldByKey(m.desc.Fields, key); ok && fp.canRead(f) {
			out = append(out, key)
		}
	}
	return out
}

func (m *readProjectionMeta) filtersFor(fp resolvedFieldPolicy) []ReadField {
	out := make([]ReadField, 0, len(m.filters))
	for _, filter := range m.filters {
		if fp.restricted && !m.filterVisible(filter, fp) {
			continue
		}
		copied := filter
		copied.Choices = slices.Clone(filter.Choices)
		out = append(out, copied)
	}
	return out
}

func (m *readProjectionMeta) filterVisible(filter ReadField, fp resolvedFieldPolicy) bool {
	if filter.Kind == resource.Search {
		return slices.ContainsFunc(m.list, func(b binding) bool {
			return b.field.Searchable && fp.canRead(b.field)
		})
	}
	f, ok := descriptorFieldByKey(m.desc.Fields, filter.Key)
	return ok && fp.canRead(f)
}

func (p *readProjection[T]) Authorize(ctx context.Context) error {
	return p.store.Authorize(ctx, resource.List)
}

func (m *readProjectionMeta) acceptsFor(q resource.Query, sorts []string, filters []ReadField) bool {
	if q.View != "" || q.PageURL != nil || q.Cursor != "" || q.Page < 0 || q.Page > maxReadPage ||
		q.PageSize != 0 && q.PageSize != m.pageSize || q.Sort != (resource.Sort{}) && !slices.Contains(sorts, q.Sort.Key) {
		return false
	}
	for key, value := range q.Filters {
		i := slices.IndexFunc(filters, func(f ReadField) bool { return f.Key == key })
		if i < 0 || value == "" {
			return false
		}
		choices := filters[i].Choices
		if len(choices) != 0 && !slices.ContainsFunc(choices, func(c resource.Choice) bool { return c.Value == value }) {
			return false
		}
	}
	return true
}

func (p *readProjection[T]) List(ctx context.Context, q resource.Query) (ReadPage, error) {
	if len(p.meta.list) == 0 {
		return ReadPage{}, resource.ErrForbidden
	}
	if err := p.Authorize(ctx); err != nil {
		return ReadPage{}, err
	}
	schemaFP, err := p.store.schemaFieldPolicy(ctx)
	if err != nil {
		return ReadPage{}, err
	}
	listCols := filterReadableBindings(p.meta.list, schemaFP)
	if len(listCols) == 0 {
		return ReadPage{}, resource.ErrForbidden
	}
	if !p.meta.acceptsFor(q, p.meta.sortsFor(schemaFP), p.meta.filtersFor(schemaFP)) {
		return ReadPage{}, resource.ErrInvalidQuery
	}
	q.PageSize = p.meta.pageSize
	result, err := p.store.readPageFor(ctx, q, schemaFP, func() (*model.Builder[T], error) {
		if p.trashedRevisions != nil {
			return p.store.listQueryForMode(ctx, q.Filters, resource.TrashedOnly, schemaFP)
		}
		return p.store.listQueryFor(ctx, q.Filters, false, schemaFP)
	})
	if err != nil {
		return ReadPage{}, err
	}
	page, err := p.projectPage(ctx, result, listCols, schemaFP)
	if err == nil && p.trashedRevisions != nil {
		*p.trashedRevisions = p.pageRevisions(result)
	}
	return page, err
}

func (p *readProjection[T]) projectPage(
	ctx context.Context, result datagrid.Page[T], listCols []binding, schemaFP resolvedFieldPolicy,
) (ReadPage, error) {
	next := result.Navigation.Next || result.Page*result.PageSize < result.Total
	out := ReadPage{
		Page: result.Page, PageSize: result.PageSize, HasNext: next && result.Page < maxReadPage,
		Items: make([]map[string]any, 0, len(result.Rows)),
	}
	for i := range result.Rows {
		if err := p.store.checkVisibility(ctx, &result.Rows[i]); err != nil {
			return ReadPage{}, err
		}
		if p.authorizeRows {
			if err := p.store.authorize(ctx, resource.List, &result.Rows[i]); err != nil {
				return ReadPage{}, err
			}
		}
		rowFP, err := p.store.recordFieldPolicy(ctx, schemaFP, result.Rows[i])
		if err != nil {
			return ReadPage{}, err
		}
		visible := filterReadableBindings(listCols, rowFP)
		if p.authorizeRows && len(visible) == 0 {
			return ReadPage{}, resource.ErrForbidden
		}
		item, err := p.meta.projectValues(reflect.ValueOf(result.Rows[i]), visible)
		if err != nil {
			return ReadPage{}, err
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (p *readProjection[T]) Read(ctx context.Context, id string) (map[string]any, error) {
	if len(p.meta.detail) == 0 {
		return nil, resource.ErrForbidden
	}
	row, err := p.store.detailRow(ctx, id)
	if err != nil {
		return nil, err
	}
	rowFP, err := p.store.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return nil, err
	}
	detailCols := filterReadableBindings(p.meta.detail, rowFP)
	if len(detailCols) == 0 {
		return nil, resource.ErrForbidden
	}
	return p.meta.projectValues(reflect.ValueOf(*row), detailCols)
}

func (m *readProjectionMeta) projectValues(v reflect.Value, fields []binding) (map[string]any, error) {
	values := make(map[string]any, len(fields))
	for _, b := range fields {
		if b.field.Column == m.key.field.Column {
			id, err := recordID(m.key, m.desc.Key, v)
			if err != nil {
				return nil, err
			}
			values[b.field.Key] = id
			continue
		}
		raw, err := v.FieldByIndexErr(b.index)
		if err != nil {
			values[b.field.Key] = nil
			continue
		}
		scalar, err := detailValue(b.readScalar(raw))
		if err != nil {
			return nil, err
		}
		values[b.field.Key] = scalar
	}
	return values, nil
}

func (b binding) readScalar(raw reflect.Value) any {
	value := b.publicValue(raw)
	if b.field.Kind != resource.Select {
		return value
	}
	// A stored key can outlive its label. Only a current label is public,
	// so even a non-nullable column can produce null for an external reader.
	key, ok := value.(string)
	if label, exists := b.choices[key]; ok && exists {
		return label
	}
	return nil
}

// ReadVersion returns the revision and projected fields from the very same
// authorized row. Only an opaque token derived from that revision is public.
func ReadVersion(ctx context.Context, plan ReadPlan, id string) (map[string]any, string, error) {
	p, ok := plan.(interface {
		ReadVersion(ctx context.Context, id string) (map[string]any, string, error)
	})
	if !ok {
		return nil, "", resource.ErrForbidden
	}
	return p.ReadVersion(ctx, id)
}

func (p *readProjection[T]) ReadVersion(ctx context.Context, id string) (map[string]any, string, error) {
	if len(p.meta.detail) == 0 || !p.store.descriptor.Versioned {
		return nil, "", resource.ErrForbidden
	}
	row, err := p.store.detailRow(ctx, id)
	if err != nil {
		return nil, "", err
	}
	rowFP, err := p.store.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return nil, "", err
	}
	detailCols := filterReadableBindings(p.meta.detail, rowFP)
	if len(detailCols) == 0 {
		return nil, "", resource.ErrForbidden
	}
	out, err := p.meta.projectValues(reflect.ValueOf(*row), detailCols)
	return out, p.store.historyRevision(*row), err
}

// UpdateReader checks visibility and edit policy against the same version
// before projecting fields for a proposed change.
type UpdateReader interface {
	ReadUpdateVersion(ctx context.Context, plan ProposalPlan, id string) (map[string]any, string, error)
}

func (p *readProjection[T]) ReadUpdateVersion(ctx context.Context, plan ProposalPlan, id string) (map[string]any, string, error) {
	w, ok := plan.(*proposalPlan[T])
	if !ok || w.store.descriptor.Key != p.store.descriptor.Key || len(p.meta.detail) == 0 {
		return nil, "", resource.ErrForbidden
	}
	if err := w.Authorize(ctx, resource.Update); err != nil {
		return nil, "", err
	}
	// The edit policy may need relations omitted from ordinary scalar reads.
	row, err := w.store.detailRow(ctx, id)
	if err != nil {
		return nil, "", err
	}
	if err = w.store.authorize(ctx, resource.Update, row); err != nil {
		return nil, "", err
	}
	rowFP, err := w.store.effectiveFieldPolicy(ctx, row)
	if err != nil {
		return nil, "", err
	}
	detailCols := filterReadableBindings(p.meta.detail, rowFP)
	if len(detailCols) == 0 {
		return nil, "", resource.ErrForbidden
	}
	out, err := p.meta.projectValues(reflect.ValueOf(*row), detailCols)
	return out, w.store.historyRevision(*row), err
}
