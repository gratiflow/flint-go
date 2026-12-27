package laravelmodel

import (
	"context"
	"fmt"
	"regexp"

	audit "github.com/assurrussa/laravel-go-audit"
	"go.laravel.com/db"
)

// HistoryDatabase identifies the pool used for built-in record history.
type HistoryDatabase interface {
	HistoryConnection() *db.DB
	HistoryConnectionName() string
}

var historyConnectionKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ConnectionName assigns a diagnostic label. It never selects a database.
func (h *HistoryOptions[T]) ConnectionName(name string) *HistoryOptions[T] {
	h.cfg.connectionName = name
	return h
}

// When filters ordinary updates, link events and views. Lifecycle events and
// version restores always remain in the journal.
func (h *HistoryOptions[T]) When(include func(context.Context, string, string) bool) *HistoryOptions[T] {
	h.cfg.include = include
	return h
}

func (s *store[T]) HistoryConnection() *db.DB {
	if s.history == nil {
		return nil
	}
	return s.history.HistoryConnection()
}

func (s *store[T]) HistoryConnectionName() string {
	if s.history == nil {
		return "default"
	}
	return s.history.HistoryConnectionName()
}

func (s *store[T]) includeHistory(ctx context.Context, kind, action string) bool {
	return s.history != nil && s.history.includeHistory(ctx, kind, action)
}

func (s *store[T]) appendHistory(ctx context.Context, entry audit.Entry) error {
	if s.history == nil {
		return nil
	}
	return s.history.appendHistory(ctx, entry)
}

func (h *modelHistory[T]) HistoryConnection() *db.DB {
	if !h.HasJournalHistory() {
		return nil
	}
	return h.s.options.Connection
}

func (h *modelHistory[T]) HistoryConnectionName() string {
	if h.HasJournalHistory() && h.cfg.connectionName != "" {
		return h.cfg.connectionName
	}
	if h.HistoryConnection() != nil {
		return "resource-" + h.s.descriptor.Key
	}
	return "default"
}

func (h *modelHistory[T]) includeHistory(ctx context.Context, kind, action string) bool {
	include := h.cfg.include
	return include == nil || include(writeAuthorityContext(ctx), kind, action)
}

// HistoryError annotates storage failures without revealing connection strings.
func HistoryError(model Compiled, err error) error {
	if source, ok := model.(HistoryDatabase); ok && source.HistoryConnection() != nil && err != nil {
		return fmt.Errorf("resource %q history connection %q (check audit migrations): %w",
			model.Definition().Key, source.HistoryConnectionName(), err)
	}
	return err
}

func (h *modelHistory[T]) appendHistory(ctx context.Context, entry audit.Entry) error {
	return HistoryError(h.s, Journal(ctx).Append(ctx, entry))
}
