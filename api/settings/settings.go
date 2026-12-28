// Package settings manages opt-in publication limits through a versioned Flint
// resource. The API reads committed limits without starting a panel.
package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// Keys accepted in Config.Editable and resource.UpdateCommand.Values.
const (
	Disabled   = "disabled"
	Operations = "operations"
	Guest      = "guest"
	List       = "list_fields"
	Detail     = "detail_fields"
	Create     = "create_fields"
	Update     = "update_fields"
	Filters    = "filters"
	Sorts      = "sorts"
	PageSize   = "page_size"
)

// Config uses the same publication declarations as api.New. Publications
// absent from Editable remain code-only.
type Config struct {
	Publications []api.Publication
	Editable     map[string][]string
	// Authorize must check management rights for both List and Update.
	Authorize func(context.Context, resource.Operation) error
}

// Manager holds immutable Go ceilings. It never caches a stored decision.
type Manager struct {
	table        string
	grantTable   string
	entries      map[string]entry
	registration flint.Registration
	compiled     laravelmodel.Compiled
}

type entry struct {
	resource       string
	pageSize       int
	options        map[string][]string
	editable       []string
	operations     []api.Operation
	endpointFields map[api.Operation][]string
}

// New uses Flint's default table prefix.
func New(cfg Config) (*Manager, error) {
	return NewWithPrefix[defaultPrefix](cfg)
}

type defaultPrefix struct{}

func (defaultPrefix) TablePrefix() string { return panelstore.DefaultPrefix }

// NewWithPrefix selects an installation-specific table. Laravel associates a
// model type with one table, so the zero value of P must return a constant prefix.
func NewWithPrefix[P interface{ TablePrefix() string }](cfg Config) (*Manager, error) {
	var prefix P
	if err := panelstore.ValidatePrefix(prefix.TablePrefix()); err != nil {
		return nil, err
	}
	if cfg.Authorize == nil || len(cfg.Editable) == 0 {
		return nil, errors.New("api settings: declare editable publications and an authorization policy")
	}
	m := &Manager{
		table: row[P]{}.TableName(), grantTable: prefix.TablePrefix() + "api_grants",
		entries: make(map[string]entry),
	}
	for _, p := range cfg.Publications {
		if _, exists := m.entries[p.Name]; exists || !identifier.Notification(p.Name) || !identifier.Resource.MatchString(p.Resource) {
			return nil, fmt.Errorf("api settings: invalid or duplicate publication %q", p.Name)
		}
		e, err := ceiling(p)
		if err != nil {
			return nil, err
		}
		m.entries[p.Name] = e
	}
	for name, editable := range cfg.Editable {
		e, ok := m.entries[name]
		if !ok || len(editable) == 0 {
			return nil, fmt.Errorf("api settings: missing publication or editable keys for %q", name)
		}
		for i, key := range editable {
			if !e.supports(key) || slices.Contains(editable[:i], key) {
				return nil, fmt.Errorf("api settings: invalid editable key %q for %q", key, name)
			}
		}
		e.editable = slices.Clone(editable)
		m.entries[name] = e
	}
	m.registration = registration[P](m, cfg.Authorize)
	compiled, err := panelweb.CompileRegistration(m.registration, nil, nil)
	if err != nil {
		return nil, err
	}
	m.compiled = compiled
	return m, nil
}

func ceiling(p api.Publication) (entry, error) {
	e := entry{resource: p.Resource, pageSize: p.PageSize, options: map[string][]string{
		List: slices.Clone(p.List), Detail: slices.Clone(p.Detail), Create: slices.Clone(p.Create), Update: slices.Clone(p.Update),
		Filters: slices.Clone(p.Filters), Sorts: slices.Clone(p.Sorts),
	}}
	if p.PageSize == 0 && (p.List != nil || slices.ContainsFunc(p.Endpoints, api.Endpoint.Paged)) {
		e.pageSize = datagrid.DefaultPageSize
	}
	for _, op := range []api.Operation{api.List, api.Detail, api.Create, api.Update, api.Delete} {
		if (op == api.Delete && p.Delete) || len(e.options[string(op)+"_fields"]) > 0 {
			e.operations = append(e.operations, op)
			e.options[Operations] = append(e.options[Operations], string(op))
		}
	}
	e.endpointFields = make(map[api.Operation][]string, len(p.Endpoints))
	for _, ep := range p.Endpoints {
		op := ep.Operation()
		if !op.Extended() || !identifier.Resource.MatchString(string(ep.Kind)) || e.endpointFields[op] != nil {
			return entry{}, fmt.Errorf("api settings: invalid or duplicate endpoint %q for %q", op, p.Name)
		}
		for i, field := range ep.Fields {
			if !identifier.Field.MatchString(field) || slices.Contains(ep.Fields[:i], field) {
				return entry{}, fmt.Errorf("api settings: invalid field %q for %q", field, op)
			}
		}
		e.operations = append(e.operations, op)
		e.endpointFields[op] = ep.AccessFields()
		for _, field := range e.endpointFields[op] {
			e.options[Operations] = append(e.options[Operations], endpointOption(op, field))
		}
	}
	for _, op := range e.operations {
		if slices.Contains(p.Guest, op) {
			e.options[Guest] = append(e.options[Guest], string(op))
		}
	}
	return e, nil
}

// Fieldless and field-bearing actions must have disjoint stored selections.
// Otherwise changing an action's writes could silently re-enable it.
func endpointOption(op api.Operation, field string) string {
	if field == "$operation" {
		return string(op)
	}
	return string(op) + ":" + field
}

func (e entry) supports(key string) bool {
	return key == Disabled || key == PageSize && e.pageSize > 0 || len(e.options[key]) > 0
}

// Resource registers the optional api-publications CRUD screen.
// Only previously seeded rows can be edited.
func (m *Manager) Resource() flint.Registration { return m.registration }

// ReadForUpdate returns the current form and revision under management policy.
func (m *Manager) ReadForUpdate(ctx context.Context, name string) (resource.Record, error) {
	if err := m.compiled.Authorize(ctx, resource.List); err != nil {
		return resource.Record{}, err
	}
	return m.compiled.Form(ctx, recordID(name), resource.Update)
}

// Update applies the same scope, field checks and revision guard as the panel.
func (m *Manager) Update(ctx context.Context, name string, cmd resource.UpdateCommand) (resource.UpdateOutcome, error) {
	if !accesscheck.AllowsMutation(ctx) {
		return resource.UpdateOutcome{}, resource.ErrForbidden
	}
	if err := m.compiled.Authorize(ctx, resource.List); err != nil {
		return resource.UpdateOutcome{}, err
	}
	return m.compiled.UpdateRecord(ctx, recordID(name), cmd)
}

func (m *Manager) managedNames() []string {
	names := slices.Sorted(maps.Keys(m.entries))
	return slices.DeleteFunc(names, func(name string) bool { return len(m.entries[name].editable) == 0 })
}

// Publication names allow dots, while Flint's record URLs do not.
func recordID(name string) string {
	return strings.NewReplacer("_", "__", ".", "_d").Replace(name)
}
