package laravelmodel

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"go.laravel.com/model"

	"github.com/gratiflow/flint-go/crud"
	"github.com/gratiflow/flint-go/resource"
)

// WidgetConfig is the validated page declaration before binding to a concrete model.
// A nil action list inherits the resource. A non-nil empty list denies all.
type WidgetConfig struct {
	PageID, WidgetKey, Resource, Command           string
	Required, Initial                              []crud.Argument
	Rows                                           []WidgetRow
	Bulk                                           []WidgetBulk
	NoImport, NoExport, NoCreate, NoBatch, History bool
	NoEdit, NoSearch, NoFilters                    bool
}

type WidgetRow struct {
	Key   string
	Local any
}

type WidgetBulk struct {
	Key   string
	Modes []SelectionMode
}

// WidgetScope is immutable after compilation. The identity covers both the
// source and its mandatory predicates, never a browser-provided query.
type WidgetScope struct {
	resource, identity  string
	noSearch, noFilters bool
	required, initial   map[string]string
	bulkOnly            map[string]bool
}

type widgetContextKey struct{}

func (w *WidgetScope) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, widgetContextKey{}, w)
}

func WidgetIdentity(ctx context.Context, key string) string {
	if w, _ := ctx.Value(widgetContextKey{}).(*WidgetScope); w != nil && w.resource == key {
		return w.identity
	}
	return ""
}

func widgetProofKey(ctx context.Context, key string) string {
	if identity := WidgetIdentity(ctx, key); identity != "" {
		return key + "@" + identity
	}
	return key
}

func (w *WidgetScope) BulkOnly(key string) bool { return w != nil && w.bulkOnly[key] }

func (w *WidgetScope) Required() map[string]string { return maps.Clone(w.required) }

func (w *WidgetScope) LockedFilter(k string) bool {
	_, required := w.required[k]
	return required || w.DisabledFilter(k)
}

func (w *WidgetScope) DisabledFilter(k string) bool {
	if k == resource.Search {
		return w.noSearch
	}
	return w.noFilters
}

func (w *WidgetScope) Check(filters map[string]string) error {
	for k, v := range filters {
		if w.DisabledFilter(k) {
			if initial, ok := w.initial[k]; !ok || initial != v {
				return resource.ErrInvalidQuery
			}
		}
	}
	for k, v := range w.required {
		if raw, ok := filters[k]; ok && raw != v {
			return resource.ErrInvalidQuery
		}
	}
	return nil
}

func (w *WidgetScope) Query(filters map[string]string, first bool, allowed []resource.Filter) (map[string]string, error) {
	if err := w.Check(filters); err != nil {
		return nil, err
	}
	out := maps.Clone(filters)
	if out == nil {
		out = make(map[string]string)
	}
	for k := range w.required {
		delete(out, k)
	}
	if first {
		for _, f := range allowed {
			if v, ok := w.initial[f.Key]; ok {
				out[f.Key] = v
			}
		}
	}
	return out, nil
}

// BindWidget shares immutable resource metadata and hooks. Only the local
// command catalogue and list defaults belong to this projection.
func BindWidget(source Compiled, cfg WidgetConfig) (Compiled, *WidgetScope, error) {
	binder, ok := source.(interface {
		bindWidget(cfg WidgetConfig) (Compiled, *WidgetScope, error)
	})
	if !ok {
		return nil, nil, errors.New("resource does not support widgets")
	}
	return binder.bindWidget(cfg)
}

func (s *store[T]) bindWidget(cfg WidgetConfig) (Compiled, *WidgetScope, error) {
	if cfg.Resource != s.descriptor.Key || cfg.PageID == "" || cfg.WidgetKey == "" {
		return nil, nil, errors.New("invalid widget source")
	}
	if cfg.Command == "" && (s.options.Targets.CustomList || len(cfg.Required) > 0 && s.options.Handlers.List != nil) {
		return nil, nil, errors.New("custom List cannot guarantee the widget selection")
	}
	w := &WidgetScope{
		resource: cfg.Resource, noFilters: cfg.NoFilters, noSearch: cfg.NoSearch,
		required: make(map[string]string), initial: make(map[string]string),
	}
	if err := s.widgetFilters(w.required, cfg.Required); err != nil {
		return nil, nil, err
	}
	if err := s.widgetFilters(w.initial, cfg.Initial); err != nil {
		return nil, nil, err
	}
	for key, value := range s.options.DefaultFilters {
		if _, ok := w.initial[key]; !ok {
			w.initial[key] = value
		}
	}
	for key := range w.required {
		for _, arg := range cfg.Initial {
			if name, _, _ := arg.Encode(); name == key {
				return nil, nil, fmt.Errorf("required filter %q cannot be initial", key)
			}
		}
		delete(w.initial, key)
	}
	id, err := commandDigest(cfg.PageID, cfg.WidgetKey, cfg.Resource, cfg.Command, w.required)
	if err != nil {
		return nil, nil, err
	}
	w.identity = id
	local := *s
	local.descriptor = s.Definition()
	local.options.DefaultFilters = nil
	local.widget = w
	if cfg.NoCreate {
		local.options.DisableCreate = true
	}
	if cfg.NoExport {
		local.exporter = nil
	} else if s.exporter != nil {
		exp := *s.exporter
		exp.drv.prepareAndStream = local.exportStream
		local.exporter = &exp
	}
	if cfg.NoImport {
		local.importer = nil
	}
	if cfg.NoBatch || cfg.Bulk != nil {
		local.batchEdit = nil
	}
	if err := local.widgetActions(cfg); err != nil {
		return nil, nil, err
	}
	return &local, w, nil
}

func (s *store[T]) widgetFilters(dst map[string]string, args []crud.Argument) error {
	for _, arg := range args {
		key, raw, err := arg.Encode()
		idx := slices.IndexFunc(s.filters, func(f filterBinding[T]) bool { return f.descriptor.Key == key })
		_, duplicate := dst[key]
		if err != nil || duplicate || idx < 0 || len(raw) > maxFilterLength {
			return fmt.Errorf("invalid widget filter %q", key)
		}
		f := s.filters[idx]
		kind := f.descriptor.Kind
		switch kind {
		case resource.Toggle:
			kind = resource.Boolean
		case resource.Search, resource.Select, resource.IntRange, resource.DateRange,
			resource.DecimalRange, resource.NumberRange, resource.MultiSelect:
			kind = resource.Text
		}
		if kind != arg.Kind() {
			return fmt.Errorf("widget filter %q requires %s", key, kind)
		}
		if _, err = f.prepare(raw, nil, resolvedFieldPolicy{}); err != nil {
			return fmt.Errorf("invalid widget filter %q: %w", key, err)
		}
		dst[key] = raw
	}
	return nil
}

func (s *store[T]) widgetScope(ctx context.Context) *WidgetScope {
	if w, ok := ctx.Value(widgetContextKey{}).(*WidgetScope); ok {
		if w == nil {
			return nil
		}
		if s.widget == nil && w.resource == s.descriptor.Key {
			return w
		}
	}
	return s.widget
}

func (s *store[T]) widgetVisible(ctx context.Context, q *model.Builder[T]) (*model.Builder[T], error) {
	w := s.widgetScope(ctx)
	if w == nil || len(w.required) == 0 {
		return q, nil
	}
	fp, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return nil, err
	}
	var projections map[string]managerProjection[T]
	if s.HasManagers() {
		// A self-relation must not rebuild this same predicate while resolving
		// its inputs. Keep resource policies here and scope displayed rows as usual.
		projections, err = s.projectionScopes(withoutWidget(ctx), s.scoped(ctx))
		if err != nil {
			return nil, err
		}
	}
	for _, f := range s.filters {
		raw, ok := w.required[f.descriptor.Key]
		if !ok {
			continue
		}
		if fp.restricted && !s.filterAllowed(f, nil, fp) {
			return nil, resource.ErrForbidden
		}
		predicate, err := f.prepare(raw, projections, fp)
		if err != nil || predicate == nil {
			return nil, resource.ErrInvalidQuery
		}
		q = q.WhereGroup(predicate)
	}
	return q, nil
}

// ResourceWidget returns the server-side binding needed to restore queued work.
func ResourceWidget(compiled Compiled) *WidgetScope {
	if s, ok := compiled.(interface{ resourceWidget() *WidgetScope }); ok {
		return s.resourceWidget()
	}
	return nil
}

func (s *store[T]) resourceWidget() *WidgetScope { return s.widget }
func (w *WidgetScope) Identity() string          { return w.identity }

// ObserveWidgetCommit distinguishes fresh writes from successful no-ops
// and receipt replays without changing the existing operation interfaces.
func ObserveWidgetCommit(ctx context.Context) (context.Context, func() bool) {
	var changed bool
	return context.WithValue(ctx, widgetCommitKey{}, func() { changed = true }), func() bool { return changed }
}

type widgetCommitKey struct{}

func noteWidgetCommit(ctx context.Context) {
	if done, _ := ctx.Value(widgetCommitKey{}).(func()); done != nil {
		done()
	}
}

func withoutWidget(ctx context.Context) context.Context {
	if _, ok := ctx.Value(widgetContextKey{}).(*WidgetScope); !ok {
		return ctx
	}
	return (*WidgetScope)(nil).Context(ctx)
}
