package laravelmodel

import (
	"context"
	"crypto/rand"
	"reflect"
	"strconv"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/resource"
)

const versionRestored = "record.version_restored"

// writePlan belongs to one call, never to a compiled model. A batch keeps
// the same operation key but captures a fresh locked row for each write.
type writePlan[T any] struct {
	checkScope     func(context.Context, *T) error
	beforeWrite    func() error
	onWritten      func(T)
	action, group  string
	recordAction   string
	scenario       string
	requireHistory bool
	skipBeforeSave bool
	metadata       map[string]any
	restore        *restoreVersion
	history        *historyBatch
}

func (s *store[T]) historyEnabled(ctx context.Context) bool {
	return s.history != nil && s.history.historyEnabled(ctx)
}

func (s *store[T]) actionPlan(ctx context.Context, key string, bulk bool) writePlan[T] {
	if s.history == nil {
		return writePlan[T]{scenario: key}
	}
	return s.history.actionPlan(ctx, key, bulk)
}

func (s *store[T]) historyHeader(ctx context.Context, row T, kind string) (audit.Entry, error) {
	if s.history == nil {
		return audit.Entry{}, nil
	}
	return s.history.historyHeader(ctx, row, kind)
}

func (s *store[T]) historyBefore(ctx context.Context, row T, kind string) (audit.Entry, error) {
	if s.history == nil {
		return audit.Entry{}, nil
	}
	return s.history.historyBefore(ctx, row, kind)
}

func (s *store[T]) historyAfter(ctx context.Context, row T, before audit.Entry, batch *historyBatch) error {
	if s.history == nil {
		return nil
	}
	return s.history.historyAfter(ctx, row, before, batch)
}

func (s *store[T]) updateHistory(ctx context.Context, row T, plan writePlan[T]) (audit.Entry, error) {
	if s.history == nil {
		return audit.Entry{}, nil
	}
	return s.history.updateHistory(ctx, row, plan)
}

func (s *store[T]) verifyHistoryRestore(ctx context.Context, row T, input resource.Mutation, plan writePlan[T]) error {
	if plan.restore == nil {
		return nil
	}
	if s.history == nil {
		return resource.ErrForbidden
	}
	return s.history.verifyHistoryRestore(ctx, row, input, plan)
}

// LogView records a detail open without granting or requiring journal read
// privileges. Resolve visibility and attribution on the writer, never from
// the values the client displayed.
func (s *store[T]) LogView(ctx context.Context, id string) error {
	if s.history == nil {
		return resource.ErrNotFound
	}
	return s.history.LogView(ctx, id)
}

func (h *modelHistory[T]) historyEnabled(ctx context.Context) bool {
	return h.HasJournalHistory() && Journal(ctx) != nil
}

func (h *modelHistory[T]) actionPlan(ctx context.Context, key string, bulk bool) writePlan[T] {
	plan := writePlan[T]{scenario: key}
	if h.historyEnabled(ctx) {
		if h.cfg.actions {
			plan.action = key
		}
		if bulk {
			plan.group = rand.Text()
		}
	}
	return plan
}

func (h *modelHistory[T]) historyHeader(ctx context.Context, row T, kind string) (audit.Entry, error) {
	_, actor, source := historyJournal(ctx)
	id, err := h.s.id(reflect.ValueOf(row))
	if err != nil {
		return audit.Entry{}, err
	}
	scope, err := h.historyScope(ctx, row)
	if err != nil {
		return audit.Entry{}, err
	}
	return audit.Entry{
		Kind: kind, Resource: h.s.descriptor.Key, RecordID: id, Scope: scope, Revision: h.s.historyRevision(row),
		Actor: actor, Source: source, Masked: h.cfg.mask,
	}, nil
}

func (h *modelHistory[T]) historyBefore(ctx context.Context, row T, kind string) (audit.Entry, error) {
	if !h.historyEnabled(ctx) {
		return audit.Entry{}, nil
	}
	entry, err := h.historyHeader(ctx, row, kind)
	if err != nil {
		return audit.Entry{}, err
	}
	entry.Before, err = h.historySnapshot(ctx, row)
	return entry, err
}

func (h *modelHistory[T]) historyAfter(ctx context.Context, row T, before audit.Entry, batch *historyBatch) error {
	if !h.historyEnabled(ctx) {
		return nil
	}
	if before.Kind == "" {
		entry, err := h.historyHeader(ctx, row, audit.Created)
		if err != nil {
			return err
		}
		entry.Action, entry.GroupID, entry.Metadata = before.Action, before.GroupID, before.Metadata
		before = entry
	}
	scope, err := h.historyScope(ctx, row)
	if err != nil {
		return err
	}
	if before.Scope != scope {
		// The new scope must not inherit the previous tenant's data.
		before.Scope = scope
		before.Before = nil
	}
	before.Revision = h.s.historyRevision(row)
	before.After, err = h.historySnapshot(ctx, row)
	if err != nil {
		return err
	}
	// Keep attribution for a real write even if it only changed masked or
	// untracked values. Trash transitions carry their own lifecycle snapshots.
	if (before.Kind == audit.Updated || before.Kind == versionRestored) && reflect.DeepEqual(before.Before, before.After) {
		before.Before, before.After = nil, nil
	}
	if batch != nil {
		return h.bufferHistory(ctx, batch, before)
	}
	return h.appendHistory(ctx, before)
}

func (h *modelHistory[T]) updateHistory(ctx context.Context, row T, plan writePlan[T]) (audit.Entry, error) {
	if !h.historyEnabled(ctx) {
		return audit.Entry{}, nil
	}
	if plan.restore == nil && !plan.requireHistory && !h.includeHistory(ctx, audit.Updated, plan.scenario) {
		return audit.Entry{}, nil
	}
	entry, err := h.historyBefore(ctx, row, audit.Updated)
	if err != nil {
		return audit.Entry{}, err
	}
	entry.Action, entry.GroupID, entry.Metadata = plan.action, plan.group, plan.metadata
	if plan.restore != nil {
		entry.Kind = versionRestored
		entry.Action = "restore_version"
		entry.Metadata = map[string]any{"source_event_id": strconv.FormatInt(plan.restore.id, 10)}
	}
	return entry, nil
}

func (m *manager[T, R]) logLinks(ctx context.Context, parent *T, kind string, ids []string) error {
	if !m.parent.historyEnabled(ctx) || !m.parent.includeHistory(ctx, kind, m.Key()) {
		return nil
	}
	entry, err := m.parent.historyHeader(ctx, *parent, kind)
	if err != nil {
		return err
	}
	entry.Action = m.Key()
	if len(ids) > 1 {
		entry.GroupID = rand.Text()
	}
	for _, id := range ids {
		entry.Metadata = map[string]any{"target": m.target.descriptor.Key, "target_id": id}
		if err := m.parent.appendHistory(ctx, entry); err != nil {
			return err
		}
	}
	return nil
}

func (m *manager[T, R]) logPivotUpdate(ctx context.Context, parent *T, id string, pivot map[string]any) error {
	const kind = "relation.pivot_updated"
	if !m.parent.historyEnabled(ctx) || !m.parent.includeHistory(ctx, kind, m.Key()) {
		return nil
	}
	entry, err := m.parent.historyHeader(ctx, *parent, kind)
	if err != nil {
		return err
	}
	entry.Action = m.Key()
	entry.Metadata = map[string]any{"target": m.target.descriptor.Key, "target_id": id, "pivot": pivot}
	return m.parent.appendHistory(ctx, entry)
}

func (h *modelHistory[T]) verifyHistoryRestore(ctx context.Context, row T, input resource.Mutation, plan writePlan[T]) error {
	if plan.restore == nil {
		return nil
	}
	return h.checkHistoryRestore(ctx, row, input, *plan.restore)
}

func (h *modelHistory[T]) LogView(ctx context.Context, id string) error {
	if !h.TracksViews() || !h.historyEnabled(ctx) {
		return resource.ErrNotFound
	}
	if !accesscheck.AllowsMutation(ctx) {
		return resource.ErrForbidden
	}
	writer, err := h.s.writeContext(ctx)
	if err != nil {
		return err
	}
	return db.Transaction(writer, func(tx context.Context) error {
		if err := h.s.checkMutationConnection(tx, h.s.scoped(tx)); err != nil {
			return err
		}
		row, err := h.s.detailRow(tx, id)
		if err != nil {
			return err
		}
		if !h.includeHistory(tx, audit.Viewed, "") {
			return nil
		}
		entry, err := h.historyHeader(tx, *row, audit.Viewed)
		if err != nil {
			return err
		}
		return h.appendHistory(tx, entry)
	})
}
