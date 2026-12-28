package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gratiflow/flint-go/datagrid"
	"github.com/gratiflow/flint-go/resource"
)

// CompileAPIRead binds a REST list/detail projection. PageSize is a ceiling.
// The optional resource.Search filter searches only published list fields.
func CompileAPIRead(source Compiled, spec ReadSpec) (ReadPlan, error) {
	reader, ok := source.(interface {
		compileAPIRead(spec ReadSpec) (ReadPlan, error)
	})
	if !ok {
		return nil, fmt.Errorf("unknown read resource %q", spec.Key)
	}
	return reader.compileAPIRead(spec)
}

type apiReadProjection[T any] struct {
	*readProjection[T]
	searchFilters []filterBinding[T]
}

func (s *store[T]) compileAPIRead(spec ReadSpec) (ReadPlan, error) {
	// A row-specific decision is only available after the SQL query. Neither
	// selection nor ordering may reveal a value that decision could hide.
	if s.hasRecordFieldPolicy() && (len(spec.Filters) != 0 || len(spec.Sorts) != 0) {
		return nil, errors.New("API filters and sorts require field access independent of the record")
	}
	if spec.Summary != nil {
		return nil, errors.New("API read does not support summaries")
	}
	if spec.PageSize < 0 || spec.PageSize > datagrid.MaxPageSize {
		return nil, errors.New("unsupported API pagination")
	}
	scoped := *s
	if spec.List != nil {
		if spec.PageSize == 0 {
			// A panel preference must not change the limit recorded at API enrollment.
			spec.PageSize = datagrid.DefaultPageSize
		}
		scoped.pagination.DefaultSize = spec.PageSize
		// REST exposes hasNext, never a total. Use one lookahead row even
		// when the same model has numbered page links in the panel.
		if scoped.pagination.Strategy == datagrid.Counted {
			scoped.pagination.Strategy = datagrid.Simple
		}
	}
	search, err := s.apiReadFilters(&spec)
	if err != nil {
		return nil, err
	}
	base, err := scoped.compileReadProjection(spec)
	if err != nil {
		return nil, err
	}
	base.authorizeRows = true
	plan := &apiReadProjection[T]{readProjection: base}
	if search {
		if err := plan.bindSearch(); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

func (s *store[T]) apiReadFilters(spec *ReadSpec) (bool, error) {
	search := slices.Index(spec.Filters, resource.Search)
	for i, key := range spec.Filters {
		if i == search {
			continue
		}
		// An arbitrary scope may inspect columns unrelated to its public key.
		fb, ok := s.filterBindingByKey(key)
		if key == resource.Search || !ok || fb.fieldKey != key || !slices.Contains(spec.List, key) {
			return false, fmt.Errorf("invalid API read filter %q", key)
		}
	}
	if search >= 0 {
		spec.Filters = slices.Delete(slices.Clone(spec.Filters), search, search+1)
	}
	return search >= 0, nil
}

func (p *apiReadProjection[T]) bindSearch() error {
	search, err := compileListSearch[T](p.meta.list)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(p.store.filters, func(f filterBinding[T]) bool { return len(f.searchFields) != 0 })
	if search.prepare == nil || index < 0 {
		return errors.New("API search requires a searchable list field")
	}
	p.searchFilters = slices.Clone(p.store.filters)
	p.searchFilters[index] = search
	f := search.descriptor
	p.meta.filters = append(p.meta.filters, ReadField{Key: f.Key, Kind: f.Kind, Label: f.Label})
	return nil
}

func (p *apiReadProjection[T]) List(ctx context.Context, q resource.Query) (ReadPage, error) {
	// Keep the original pagination and default filters for panel and MCP reads.
	// Only a submitted search replaces the host's search predicate.
	plan := *p.readProjection
	local := *plan.store
	if q.PageSize > 0 && q.PageSize <= p.meta.pageSize {
		plan.meta.pageSize = q.PageSize
		local.pagination.DefaultSize = q.PageSize
	}
	if term, ok := q.Filters[resource.Search]; ok && p.searchFilters != nil {
		if strings.TrimSpace(term) == "" {
			return ReadPage{}, resource.ErrInvalidQuery
		}
		local.filters = p.searchFilters
	}
	plan.store = &local
	return plan.List(ctx, q)
}

// VersionedPage pairs each projected row with its revision at read time.
type VersionedPage struct {
	ReadPage
	Revisions []string `json:"revisions,omitempty"`
}

func (p *readProjection[T]) pageRevisions(result datagrid.Page[T]) []string {
	if !p.store.descriptor.Versioned {
		return nil
	}
	revisions := make([]string, 0, len(result.Rows))
	for _, row := range result.Rows {
		revisions = append(revisions, p.store.historyRevision(row))
	}
	return revisions
}

// APITrash runs the normal row and field projection over deleted rows.
func APITrash(ctx context.Context, plan ReadPlan, q resource.Query) (VersionedPage, error) {
	reader, ok := plan.(interface {
		trashPage(ctx context.Context, query resource.Query) (VersionedPage, error)
	})
	if !ok {
		return VersionedPage{}, resource.ErrForbidden
	}
	return reader.trashPage(ctx, q)
}

func (p *apiReadProjection[T]) trashPage(ctx context.Context, q resource.Query) (VersionedPage, error) {
	if !p.store.descriptor.SoftDelete {
		return VersionedPage{}, resource.ErrForbidden
	}
	var out VersionedPage
	local, read := *p, *p.readProjection
	read.trashedRevisions = &out.Revisions
	local.readProjection = &read
	page, err := local.List(ctx, q)
	out.ReadPage = page
	return out, err
}

// RequiresAccessDecision detects models whose row restrictions depend on
// resolved RBAC grants. A standalone publication must supply those grants.
func RequiresAccessDecision(source Compiled) bool {
	scoped, ok := source.(interface{ requiresAccessDecision() bool })
	return !ok || scoped.requiresAccessDecision()
}

func (s *store[T]) requiresAccessDecision() bool {
	return s.options.AccessScopes != nil || s.options.AccessScopeQuery != nil
}
