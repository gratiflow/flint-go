package laravelmodel

import (
	"bytes"
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/resource"
)

type historyConfig struct {
	connectionName                         string
	include                                func(context.Context, string, string) bool
	fields, mask, groups                   []string
	actions, restore, transactional, views bool
	batchVersions                          bool
	external                               HistorySource
	columns                                []binding
	restorable                             []string
	archived                               func(context.Context, any, string, string) error
	view                                   func(context.Context, any) error
	restorePolicy                          func(context.Context, any) error
	scope                                  func(context.Context, any) (string, error)
}

type historyUpdateMeta struct {
	action         string
	group          string
	scenario       string
	requireHistory bool
	metadata       map[string]any
	restore        *restoreVersion
}

// HistoryOptions declares a record history. Only named fields and groups are
// collected. Recording does not by itself grant permission to read the journal.
type HistoryOptions[T any] struct {
	cfg historyConfig
}

// History starts with event metadata only.
func History[T any]() *HistoryOptions[T] {
	return &HistoryOptions[T]{}
}

// Fields permits snapshots of the named readable public scalar fields.
func (h *HistoryOptions[T]) Fields(keys ...string) *HistoryOptions[T] {
	h.cfg.fields = slices.Clone(keys)
	return h
}

// Mask replaces the specified tracked fields before they reach storage.
func (h *HistoryOptions[T]) Mask(keys ...string) *HistoryOptions[T] {
	h.cfg.mask = slices.Clone(keys)
	return h
}

// Repeaters includes the declared detail fields of named owned collections.
func (h *HistoryOptions[T]) Repeaters(keys ...string) *HistoryOptions[T] {
	h.cfg.groups = slices.Clone(keys)
	return h
}

// AuthorizeArchivedRow lets the host approve historical values of removed
// child rows. Active rows always require the repeater's current list policy.
func (h *HistoryOptions[T]) AuthorizeArchivedRow(fn func(context.Context, T, string, string) error) *HistoryOptions[T] {
	if fn == nil {
		h.cfg.archived = nil
	} else {
		h.cfg.archived = func(ctx context.Context, raw any, key, id string) error {
			row, ok := raw.(T)
			if !ok {
				return errors.New("unexpected history record type")
			}
			return fn(ctx, row, key, id)
		}
	}
	return h
}

// TransactionalWriters confirms that every custom writer uses the current
// transaction, returns database errors and updates the supplied model.
func (h *HistoryOptions[T]) TransactionalWriters() *HistoryOptions[T] {
	h.cfg.transactional = true
	return h
}

// TrackActions includes the registered action key, never its submitted form.
func (h *HistoryOptions[T]) TrackActions() *HistoryOptions[T] {
	h.cfg.actions = true
	return h
}

// BatchVersions buffers projected entries during import, batch edit and
// fixed-value bulk updates. All entries are persisted in the same transaction
// as the mutations. Leave this disabled when hooks or policies need to read
// previous rows' history before the operation has finished.
func (h *HistoryOptions[T]) BatchVersions() *HistoryOptions[T] {
	h.cfg.batchVersions = true
	return h
}

// TrackViews opts into explicit detail-open events, without logging list reads.
func (h *HistoryOptions[T]) TrackViews() *HistoryOptions[T] {
	h.cfg.views = true
	return h
}

// Scope binds events to a stable host partition when Flint Access is absent.
func (h *HistoryOptions[T]) Scope(fn func(context.Context, T) (string, error)) *HistoryOptions[T] {
	if fn == nil {
		h.cfg.scope = nil
	} else {
		h.cfg.scope = func(ctx context.Context, raw any) (string, error) {
			row, ok := raw.(T)
			if !ok {
				return "", errors.New("unexpected history record type")
			}
			return fn(ctx, row)
		}
	}
	return h
}

// AuthorizeView adds the history permission to the existing detail checks.
func (h *HistoryOptions[T]) AuthorizeView(fn func(context.Context, T) error) *HistoryOptions[T] {
	if fn == nil {
		h.cfg.view = nil
	} else {
		h.cfg.view = func(ctx context.Context, raw any) error {
			row, ok := raw.(T)
			if !ok {
				return errors.New("unexpected history record type")
			}
			return fn(ctx, row)
		}
	}
	return h
}

// AllowRestore enables restoration of eligible fields on a versioned model.
func (h *HistoryOptions[T]) AllowRestore() *HistoryOptions[T] {
	h.cfg.restore = true
	return h
}

// AuthorizeRestore supplies the additional policy for version restoration.
func (h *HistoryOptions[T]) AuthorizeRestore(fn func(context.Context, T) error) *HistoryOptions[T] {
	if fn == nil {
		h.cfg.restorePolicy = nil
	} else {
		h.cfg.restorePolicy = func(ctx context.Context, raw any) error {
			row, ok := raw.(T)
			if !ok {
				return errors.New("unexpected history record type")
			}
			return fn(ctx, row)
		}
	}
	return h
}

// HistoryAccess describes what the caller may see and restore right now.
// Groups lists the allowed value keys for each repeater.
type HistoryAccess struct {
	FieldsInfo                 []resource.Field
	GroupLabels                map[string]resource.Repeater
	currentRows                map[string]map[string]bool
	archived                   func(context.Context, string, string) error
	Scope, Revision            string
	Fields, Masked, Restorable []string
	Groups                     map[string][]string
	GroupFields                map[string][]resource.Field
	Current                    map[string]any
}

// CanReadRow checks current collection membership and, only when explicitly
// authorized, historical rows no longer present in the current collection.
func (a HistoryAccess) CanReadRow(ctx context.Context, key, id string) bool {
	current, ok := a.currentRows[key]
	if !ok || id == "" {
		return false
	}
	return current[id] || (a.archived != nil && a.archived(ctx, key, id) == nil)
}

func (s *store[T]) bindHistory() error {
	if s.options.History == nil {
		return nil
	}
	cfg := s.options.History.cfg
	cfg.columns = nil
	cfg.restorable = nil
	groupKeys := make([]string, len(s.groups))
	for i, g := range s.groups {
		groupKeys[i] = g.groupKey()
	}
	hasCustomWriters := s.options.Create != nil || s.options.Update != nil || s.options.Delete != nil
	if err := cfg.validateAndBind(historyBindSpec{
		versioned:        s.descriptor.Versioned,
		hasView:          cfg.view != nil,
		hasRestorePolicy: cfg.restorePolicy != nil,
		hasScope:         cfg.scope != nil,
		hasAccessScopes:  s.options.AccessScopes != nil,
		hasCustomWriters: hasCustomWriters,
		fields:           s.fields,
		groupKeys:        groupKeys,
		reserved:         s.reservedActionColumns(),
		actionWrites:     s.actionWritesColumn,
	}); err != nil {
		return err
	}
	drv := historyDriver{
		owner:            s,
		resourceKey:      s.descriptor.Key,
		descriptorFields: s.descriptor.Fields,
		key:              s.key,
		revision:         s.revision,
		versioned:        s.descriptor.Versioned,
		connection:       s.options.Connection,
		hasAccessScopes:  s.options.AccessScopes != nil,
		authorizeOp:      s.Authorize,
		writeContext:     s.writeContext,
		checkMutConn: func(ctx context.Context) error {
			return s.checkMutationConnection(ctx, s.scoped(ctx))
		},
		detailRow: func(ctx context.Context, id string) (any, any, error) {
			row, err := s.detailRow(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			return *row, row, nil
		},
		authorizeUpdate: func(ctx context.Context, rawPtr any) error {
			row, ok := rawPtr.(*T)
			if !ok {
				return errors.New("unexpected history record pointer type")
			}
			return s.authorize(ctx, resource.Update, row)
		},
		effectivePolicy: func(ctx context.Context, raw any) (resolvedFieldPolicy, error) {
			if ptr, ok := raw.(*T); ok {
				return s.effectiveFieldPolicy(ctx, ptr)
			}
			row, ok := raw.(T)
			if !ok {
				return resolvedFieldPolicy{}, errors.New("unexpected history record type")
			}
			return s.effectiveFieldPolicy(ctx, &row)
		},
		snapshotExtras: s.historySnapshotExtras,
		groupAccess:    s.historyGroupAccess,
	}
	if s.options.AccessScopes != nil {
		drv.exactScope = func(ctx context.Context, raw any) (string, error) {
			row, ok := raw.(T)
			if !ok {
				return "", errors.New("unexpected history record type")
			}
			return s.exactScope(ctx, row)
		}
	}
	s.history = &modelHistory{drv: drv, cfg: cfg}
	return nil
}

func (s *store[T]) historySnapshotExtras(
	ctx context.Context, raw any, groups []string, values map[string]any,
) (map[string]any, error) {
	row, ok := raw.(T)
	if !ok {
		return nil, errors.New("unexpected history record type")
	}
	for _, g := range s.groups {
		if !slices.Contains(groups, g.groupKey()) {
			continue
		}
		items, err := g.historyRows(ctx, row)
		if err != nil {
			return nil, err
		}
		if values == nil {
			values = make(map[string]any)
		}
		values[g.groupKey()] = items
	}
	for _, m := range s.many {
		if len(m.pivotSpecs()) == 0 {
			continue
		}
		ids, err := m.current(ctx, row, false)
		if err != nil {
			return nil, err
		}
		fp, err := s.effectiveFieldPolicy(ctx, &row)
		if err != nil {
			return nil, err
		}
		if !fp.canRead(m.metadata()) {
			continue
		}
		pivotVals, err := m.currentPivot(ctx, row, ids, fp)
		if err != nil {
			return nil, err
		}
		if values == nil {
			values = make(map[string]any)
		}
		values[m.metadata().Key] = map[string]any{"ids": ids, "pivot": pivotVals}
	}
	return values, nil
}

func (s *store[T]) historyGroupAccess(ctx context.Context, raw any, groups []string, result *HistoryAccess) error {
	row, ok := raw.(T)
	if !ok {
		return errors.New("unexpected history record type")
	}
	for _, g := range s.groups {
		key := g.groupKey()
		if !slices.Contains(groups, key) {
			continue
		}
		fields, ids, err := g.historyFields(ctx, row)
		if errors.Is(err, resource.ErrForbidden) || errors.Is(err, resource.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		group := g.metadata()
		result.GroupLabels[key] = resource.Repeater{Key: group.Key, Label: group.Label, Labels: group.Labels}
		result.currentRows[key] = ids
		result.GroupFields[key] = fields
		for _, f := range fields {
			result.Groups[key] = append(result.Groups[key], f.Key)
		}
	}
	return nil
}

func (s *store[T]) historyConfig() *historyConfig {
	if s.history == nil {
		return nil
	}
	return s.history.config()
}

// TracksViews reports whether opening a detail should emit an audit event.
func (s *store[T]) TracksViews() bool {
	return s.history != nil && s.history.TracksViews()
}

// HasHistory reports whether the resource opts in, independently of the host journal.
func (s *store[T]) HasHistory() bool { return s.history != nil }

func (s *store[T]) historyScope(ctx context.Context, row T) (string, error) {
	if s.options.AccessScopes != nil {
		return s.exactScope(ctx, row)
	}
	if s.history != nil {
		return s.history.historyScope(ctx, row)
	}
	return "", nil
}

func (s *store[T]) authorizeHistory(ctx context.Context, row T) error {
	if s.history == nil {
		return resource.ErrForbidden
	}
	return s.history.authorizeHistory(ctx, row)
}

func (s *store[T]) historyRevision(row T) string {
	if revision, ok := s.version(row); ok {
		return strconv.FormatInt(revision, 10)
	}
	return ""
}

// HistoryScope checks access to an event's subject without resolving fields,
// repeater rows or restoration permissions for the global journal.
func (s *store[T]) HistoryScope(ctx context.Context, id string) (string, error) {
	if s.history == nil {
		return "", resource.ErrNotFound
	}
	return s.history.HistoryScope(ctx, id)
}

// HistoryAccess checks the same current row, scope and read policy as ReadRecord.
func (s *store[T]) HistoryAccess(ctx context.Context, id string) (HistoryAccess, error) {
	if s.history == nil {
		return HistoryAccess{}, resource.ErrNotFound
	}
	return s.history.HistoryAccess(ctx, id)
}

type historyBindSpec struct {
	versioned        bool
	hasView          bool
	hasRestorePolicy bool
	hasScope         bool
	hasAccessScopes  bool
	hasCustomWriters bool
	fields           []binding
	groupKeys        []string
	reserved         map[string]bool
	actionWrites     func(string) bool
}

func (h *historyConfig) validateAndBind(spec historyBindSpec) error {
	if h.connectionName != "" && !historyConnectionKey.MatchString(h.connectionName) {
		return errors.New("history connection name must be a simple key")
	}
	if h.external != nil && (h.include != nil || h.connectionName != "") {
		return errors.New("external history does not support When or ConnectionName")
	}
	if h.external != nil && h.batchVersions {
		return errors.New("external history does not support BatchVersions")
	}
	if err := h.validateExternal(spec.hasView); err != nil {
		return err
	}
	if h.restore && (!spec.versioned || !spec.hasRestorePolicy || !spec.hasView) {
		return errors.New("history restore requires a revision and view and restore policies")
	}
	if spec.hasScope && spec.hasAccessScopes {
		return errors.New("history uses the existing access scope resolver")
	}
	if h.external == nil && !h.transactional && spec.hasCustomWriters {
		return errors.New("automatic history requires native model writers or TransactionalWriters")
	}
	for _, k := range h.mask {
		if !slices.Contains(h.fields, k) {
			return fmt.Errorf("history mask requires a tracked field %q", k)
		}
	}
	for i, k := range h.groups {
		if slices.Contains(h.groups[:i], k) || !slices.Contains(spec.groupKeys, k) {
			return fmt.Errorf("invalid or duplicate history repeater %q", k)
		}
	}
	return h.bindFields(spec.fields, spec.reserved, spec.actionWrites)
}

func (h *historyConfig) bindFields(fields []binding, reserved map[string]bool, actionWrites func(string) bool) error {
	maskedColumns := make(map[string]bool, len(h.fields))
	for i, k := range h.fields {
		n := slices.IndexFunc(fields, func(f binding) bool { return f.field.Key == k })
		if n < 0 || slices.Contains(h.fields[:i], k) {
			return fmt.Errorf("unknown or duplicate history field %q", k)
		}
		f := fields[n]
		if !f.historyField() {
			return fmt.Errorf("unsupported history field %q", k)
		}
		masked := slices.Contains(h.mask, k)
		if previous, ok := maskedColumns[f.field.Column]; ok && previous != masked {
			return fmt.Errorf("history field %q conflicts with another mask for column %q", k, f.field.Column)
		}
		maskedColumns[f.field.Column] = masked
		h.columns = append(h.columns, f)
		if h.restore && f.field.Update && !f.customInitialDecoder() && !reserved[f.field.Column] &&
			!actionWrites(f.field.Column) && !masked {
			h.restorable = append(h.restorable, k)
		}
	}
	return nil
}

func (h *historyConfig) accessFieldsFor(
	v reflect.Value, fp resolvedFieldPolicy,
) (cols []binding, fields, masked []string, current map[string]any) {
	if !fp.restricted {
		return h.columns, slices.Clone(h.fields), slices.Clone(h.mask), h.values(v)
	}
	cols = make([]binding, 0, len(h.columns))
	fields = make([]string, 0, len(h.fields))
	masked = slices.Clone(h.mask)
	if len(h.columns) > 0 {
		current = make(map[string]any, len(h.columns))
	}
	for _, b := range h.columns {
		if !fp.canRead(b.field) {
			if !slices.Contains(masked, b.field.Key) {
				masked = append(masked, b.field.Key)
			}
			continue
		}
		cols = append(cols, b)
		fields = append(fields, b.field.Key)
		if slices.Contains(h.mask, b.field.Key) {
			current[b.field.Key] = "***"
		} else {
			current[b.field.Key] = b.historyValue(v)
		}
	}
	return cols, fields, masked, current
}

func (h *historyConfig) restorableFieldsFor(fields []resource.Field, fp resolvedFieldPolicy) []string {
	if !fp.restricted {
		return slices.Clone(h.restorable)
	}
	out := make([]string, 0, len(h.restorable))
	for _, key := range h.restorable {
		if f, ok := descriptorFieldByKey(fields, key); ok && fp.canRead(f) && fp.canUpdate(f) {
			out = append(out, key)
		}
	}
	return out
}

func (h *historyConfig) verifyRestoreValues(
	entryAfter map[string]any, entryMasked []string, inputValues map[string]json.RawMessage, checkOwnMask bool,
) error {
	for key, raw := range inputValues {
		field, ok := entryAfter[key]
		if !ok || slices.Contains(entryMasked, key) || (checkOwnMask && slices.Contains(h.mask, key)) ||
			!slices.Contains(h.restorable, key) {
			return resource.ErrForbidden
		}
		expected, err := json.Marshal(field)
		if err != nil || !bytes.Equal(expected, raw) {
			return resource.ErrForbidden
		}
	}
	return nil
}

func (b binding) historyField() bool {
	return !b.aggregate && !b.field.HideOnDetail && b.readablePrimitive()
}

// Snapshots and downloads must not bypass a formatter or wire encoder
// which might intentionally withhold the original value from a reader.
func (b binding) readablePrimitive() bool {
	f := b.field
	if !f.Read || f.Upload != nil || f.Kind == resource.RichText ||
		f.Kind == resource.HTML || f.Kind == resource.JSON ||
		f.Kind == resource.KeyValue || f.Kind == resource.JSONRepeater || f.Kind == resource.Tags ||
		f.Component != "" || f.Display != "" || f.ListText != nil ||
		b.relation || b.projection != nil {
		return false
	}
	switch f.Kind {
	case resource.MultiSelect, resource.Date, resource.DateTime, resource.Decimal, resource.Float:
		// Native adapters emit explicit public wire scalars or choice keys.
		return true
	}
	t := reflect.PointerTo(b.scalarType())
	return !t.Implements(reflect.TypeFor[json.Marshaler]()) && !t.Implements(reflect.TypeFor[encoding.TextMarshaler]())
}

type restoreVersion struct {
	id         int64
	externalID string
	scope      string
}
type restoreKey struct{}

// WithHistoryRestore marks an ordinary patch after the server has resolved the
// requested event, checked its lifecycle and limited the selected fields.
func WithHistoryRestore(ctx context.Context, versionID int64, scope string) context.Context {
	return context.WithValue(ctx, restoreKey{}, restoreVersion{id: versionID, scope: scope})
}

type historyDriver struct {
	owner            Compiled
	resourceKey      string
	descriptorFields []resource.Field
	key              binding
	revision         binding
	versioned        bool
	connection       *db.DB
	hasAccessScopes  bool
	authorizeOp      func(context.Context, resource.Operation) error
	authorizeUpdate  func(context.Context, any) error
	detailRow        func(context.Context, string) (any, any, error)
	exactScope       func(context.Context, any) (string, error)
	effectivePolicy  func(context.Context, any) (resolvedFieldPolicy, error)
	writeContext     func(context.Context) (context.Context, error)
	checkMutConn     func(context.Context) error
	snapshotExtras   func(context.Context, any, []string, map[string]any) (map[string]any, error)
	groupAccess      func(context.Context, any, []string, *HistoryAccess) error
}

type modelHistory struct {
	drv historyDriver
	cfg historyConfig
}

func (h *modelHistory) config() *historyConfig { return &h.cfg }
func (h *modelHistory) TracksViews() bool      { return h.cfg.views }

func (h *modelHistory) rowRevision(row reflect.Value) string {
	if !h.drv.versioned {
		return ""
	}
	return strconv.FormatInt(row.FieldByIndex(h.drv.revision.index).Int(), 10)
}

func (h *modelHistory) historyScope(ctx context.Context, raw any) (string, error) {
	if h.drv.hasAccessScopes {
		return h.drv.exactScope(ctx, raw)
	}
	if h.cfg.scope != nil {
		key, err := h.cfg.scope(writeAuthorityContext(ctx), raw)
		if err == nil && strings.TrimSpace(key) == "" {
			return "", resource.ErrForbidden
		}
		return key, err
	}
	return "", nil
}

func (h *modelHistory) authorizeHistory(ctx context.Context, raw any) error {
	if h.cfg.view == nil {
		return resource.ErrForbidden
	}
	return h.cfg.view(writeAuthorityContext(ctx), raw)
}

func (h *modelHistory) historyRow(ctx context.Context, id string) (rowVal, rowPtr any, scope string, err error) {
	if h.drv.connection == nil {
		if err = h.drv.checkMutConn(ctx); err != nil {
			return nil, nil, "", err
		}
	}
	rowVal, rowPtr, err = h.drv.detailRow(ctx, id)
	if err != nil {
		return nil, nil, "", err
	}
	if err = h.authorizeHistory(ctx, rowVal); err != nil {
		return nil, nil, "", err
	}
	scope, err = h.historyScope(ctx, rowVal)
	return rowVal, rowPtr, scope, err
}

func (h *modelHistory) HistoryScope(ctx context.Context, id string) (string, error) {
	_, _, scope, err := h.historyRow(ctx, id)
	return scope, err
}

func (h *modelHistory) HistoryAccess(ctx context.Context, id string) (HistoryAccess, error) {
	var result HistoryAccess
	rowVal, rowPtr, scope, err := h.historyRow(ctx, id)
	if err != nil {
		return result, err
	}
	rowFP, err := h.drv.effectivePolicy(ctx, rowPtr)
	if err != nil {
		return result, err
	}
	rv := reflect.ValueOf(rowVal)
	visibleCols, visibleFields, masked, current := h.cfg.accessFieldsFor(rv, rowFP)
	result = HistoryAccess{
		Scope: scope, Revision: h.rowRevision(rv), Fields: visibleFields,
		Masked: masked, Current: current,
		Groups: make(map[string][]string), GroupFields: make(map[string][]resource.Field),
		FieldsInfo: historyFieldInfo(visibleCols), GroupLabels: make(map[string]resource.Repeater),
		currentRows: make(map[string]map[string]bool),
	}
	if h.cfg.archived != nil {
		result.archived = func(ctx context.Context, key, id string) error {
			return h.cfg.archived(ctx, rowVal, key, id)
		}
	}
	if err := h.drv.groupAccess(ctx, rowVal, h.cfg.groups, &result); err != nil {
		return HistoryAccess{}, err
	}
	if h.cfg.restore && accesscheck.AllowsMutation(ctx) {
		if err := h.canRestoreHistory(ctx, rowVal, rowPtr); err == nil {
			result.Restorable = h.cfg.restorableFieldsFor(h.drv.descriptorFields, rowFP)
		} else if !errors.Is(err, resource.ErrForbidden) && !errors.Is(err, resource.ErrNotFound) {
			return HistoryAccess{}, err
		}
	}
	return result, nil
}

func (h *modelHistory) canRestoreHistory(ctx context.Context, rowVal, rowPtr any) error {
	if err := h.drv.authorizeUpdate(ctx, rowPtr); err != nil {
		return err
	}
	return h.cfg.restorePolicy(writeAuthorityContext(ctx), rowVal)
}

func (h *modelHistory) checkHistoryRestore(ctx context.Context, row any, input resource.Mutation, restore restoreVersion) error {
	if !h.cfg.restore ||
		!accesscheck.AllowsMutation(ctx) || len(input.Values) == 0 || len(input.Repeaters)+len(input.Removed)+
		len(input.StoredFiles)+len(input.Uploads) > 0 {
		return resource.ErrForbidden
	}
	if h.HasExternalHistory() {
		if restore.externalID == "" {
			return resource.ErrForbidden
		}
	} else if !h.historyEnabled(ctx) || restore.id <= 0 {
		return resource.ErrForbidden
	}
	// The locked lookup verifies row visibility. Also recheck the host's
	// list grant, which may have changed since opening the history.
	if err := h.drv.authorizeOp(ctx, resource.List); err != nil {
		return err
	}
	if err := h.authorizeHistory(ctx, row); err != nil {
		return err
	}
	scope, err := h.historyScope(ctx, row)
	if err != nil {
		return err
	}
	if scope != restore.scope {
		return resource.ErrForbidden
	}
	if err := h.cfg.restorePolicy(writeAuthorityContext(ctx), row); err != nil {
		return err
	}
	rowFP, err := h.drv.effectivePolicy(ctx, row)
	if err != nil {
		return err
	}
	if rowFP.restricted {
		for key := range input.Values {
			if f, ok := descriptorFieldByKey(h.drv.descriptorFields, key); !ok || !rowFP.canRead(f) || !rowFP.canUpdate(f) {
				return resource.ErrForbidden
			}
		}
	}
	if h.HasExternalHistory() {
		return h.verifyExternalRestoreVersion(ctx, row, input, restore)
	}
	return h.verifyRestoreVersion(ctx, row, input, restore)
}

func (h *modelHistory) verifyRestoreVersion(
	ctx context.Context, row any, input resource.Mutation, restore restoreVersion,
) error {
	id, err := recordID(h.drv.key, h.drv.resourceKey, reflect.ValueOf(row))
	if err != nil {
		return err
	}
	entry, err := Journal(ctx).Find(ctx, audit.Subject(h.drv.resourceKey, id), restore.id)
	if errors.Is(err, audit.ErrNotFound) || errors.Is(err, audit.ErrForbidden) {
		return resource.ErrNotFound
	}
	if err != nil {
		return err
	}
	if entry.Scope != restore.scope || !entry.HasVersion {
		return resource.ErrForbidden
	}
	return h.cfg.verifyRestoreValues(entry.After, entry.Masked, input.Values, false)
}
