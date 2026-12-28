package laravelmodel

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/gratiflow/flint-go/resource"
)

// HistoryQuery describes a bounded read-only page request to an external history backend.
type HistoryQuery struct {
	Resource string
	RecordID string
	Scope    string
	Cursor   string
	Limit    int
}

// ExternalHistoryEntry is one historical event supplied by a host-owned external history source.
// Flint filters Before/After through the resource's declared History.Fields allowlist and Mask list.
// CompleteSnapshot must be true before Flint will ever permit restoring fields from this event.
type ExternalHistoryEntry struct {
	ID               string
	Kind             string
	Action           string
	Actor            string
	Source           string
	Outcome          string
	Revision         string
	GroupID          string
	Scope            string
	CreatedAt        time.Time
	Before           map[string]any
	After            map[string]any
	Masked           []string
	CompleteSnapshot bool
}

// ExternalHistoryPage is one bounded page returned by an external HistorySource.
type ExternalHistoryPage struct {
	Entries []ExternalHistoryEntry
	Next    string
}

// HistorySource supplies read-only record history from a host-owned store (for example
// another database, event log, or archive) without requiring laravel-go-audit.
type HistorySource interface {
	List(ctx context.Context, query HistoryQuery) (ExternalHistoryPage, error)
}

// HistoryVersionFinder is optionally implemented by a HistorySource to support
// version comparison and—when AllowRestore is also declared and entries mark
// CompleteSnapshot—version restoration.
type HistoryVersionFinder interface {
	Find(ctx context.Context, resourceKey, recordID, versionID string) (ExternalHistoryEntry, error)
}

// ExternalSource binds a read-only external history source to this resource.
// Flint does not write mutations to an external source and does not require Config.Journal.
func (h *HistoryOptions[T]) ExternalSource(source HistorySource) *HistoryOptions[T] {
	h.cfg.external = source
	return h
}

// IsExternal reports whether history is served from a host-owned ExternalSource.
func (h *HistoryOptions[T]) IsExternal() bool {
	return h != nil && h.cfg.external != nil
}

// HasExternalHistory reports whether this resource serves history from an ExternalSource.
func (s *store[T]) HasExternalHistory() bool {
	return s.history != nil && s.history.HasExternalHistory()
}

// HasJournalHistory reports whether this resource uses the built-in laravel-go-audit journal.
func (s *store[T]) HasJournalHistory() bool {
	return s.history != nil && s.history.HasJournalHistory()
}

// ExternalHistorySource returns the configured read-only external source, or nil.
func (s *store[T]) ExternalHistorySource() HistorySource {
	if s.history == nil {
		return nil
	}
	return s.history.ExternalHistorySource()
}

func (s *store[T]) historyReadable(ctx context.Context) bool {
	return s.history != nil && s.history.historyReadable(ctx)
}

// WithExternalHistoryRestore marks an ordinary patch after the server has verified
// an external complete-snapshot version and limited the selected fields.
func WithExternalHistoryRestore(ctx context.Context, versionID, scope string) context.Context {
	return context.WithValue(ctx, restoreKey{}, restoreVersion{externalID: versionID, scope: scope})
}

func (h *historyConfig) validateExternal(hasView bool) error {
	if h.external == nil {
		return nil
	}
	if !hasView {
		return errors.New("external history requires AuthorizeView")
	}
	if h.views || h.actions {
		return errors.New("external history does not support TrackViews or TrackActions")
	}
	if h.restore {
		if _, ok := h.external.(HistoryVersionFinder); !ok {
			return errors.New("external history restore requires HistoryVersionFinder")
		}
	}
	return nil
}

func (h *modelHistory) HasExternalHistory() bool { return h.cfg.external != nil }
func (h *modelHistory) HasJournalHistory() bool  { return h.cfg.external == nil }

func (h *modelHistory) ExternalHistorySource() HistorySource { return h.cfg.external }

func (h *modelHistory) historyReadable(ctx context.Context) bool {
	return h.HasExternalHistory() || h.historyEnabled(ctx)
}

func (h *modelHistory) verifyExternalRestoreVersion(
	ctx context.Context, row any, input resource.Mutation, restore restoreVersion,
) error {
	finder, ok := h.cfg.external.(HistoryVersionFinder)
	if !ok || restore.externalID == "" {
		return resource.ErrForbidden
	}
	id, err := recordID(h.drv.key, h.drv.resourceKey, reflect.ValueOf(row))
	if err != nil {
		return err
	}
	entry, err := finder.Find(writeAuthorityContext(ctx), h.drv.resourceKey, id, restore.externalID)
	if errors.Is(err, resource.ErrNotFound) || errors.Is(err, resource.ErrForbidden) {
		return err
	}
	if err != nil {
		return err
	}
	if entry.ID != restore.externalID || entry.Scope != restore.scope || !entry.CompleteSnapshot || entry.After == nil {
		return resource.ErrForbidden
	}
	return h.cfg.verifyRestoreValues(entry.After, entry.Masked, input.Values, true)
}
