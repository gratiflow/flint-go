package api

import (
	"errors"
	"net/http"
	"net/url"
	"slices"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/history"
	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func (e endpoint) validateHistory() error {
	aud, ok := e.model.(laravelmodel.Auditable)
	if !ok || !aud.HasHistory() {
		return errors.New("resource has no history")
	}
	if source := aud.ExternalHistorySource(); source != nil {
		if _, ok := source.(laravelmodel.HistoryVersionFinder); e.ext.Kind != History && !ok {
			return errors.New("external versions require HistoryVersionFinder")
		}
	} else if e.journal == nil {
		return errors.New("history requires a journal")
	}
	return laravelmodel.ValidateHistoryFields(e.model, e.ext.Fields, e.ext.Kind == RestoreVersion)
}

// Event headers, actor identities, panel links and restoration permissions are
// outside the history projection, even for a host-provided response formatter.
type historyPage struct {
	Entries  []historyEntry `json:"entries"`
	Revision string         `json:"revision,omitempty"`
	Next     string         `json:"next,omitempty"`
}

type historyEntry struct {
	ID      string          `json:"id"`
	Version bool            `json:"version"`
	Changes []historyChange `json:"changes"`
}

type historyChange struct {
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (e endpoint) historyChanges(changes []history.Change) []historyChange {
	out := make([]historyChange, 0, len(changes))
	for _, c := range changes {
		if slices.Contains(e.ext.Fields, c.Key) {
			out = append(out, historyChange{Key: c.Key, Before: c.Before, After: c.After})
		}
	}
	return out
}

func historyQuery(raw string, op Operation) (url.Values, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, resource.ErrInvalidQuery
	}
	for _, values := range q {
		if len(values) != 1 || values[0] == "" {
			return nil, resource.ErrInvalidQuery
		}
	}
	if op == History && (len(q) == 0 || len(q) == 1 && q.Has("cursor")) {
		return q, nil
	}
	if op == Compare && len(q) == 2 && q.Has("from") && q.Has("to") {
		return q, nil
	}
	return nil, resource.ErrInvalidQuery
}

func (e endpoint) runHistory(r *web.Request) (result, error) {
	view, err := history.Open(r.Context(), e.model, r.PathValue("id"), panelweb.NoticeLocale(r))
	if err != nil {
		return result{}, err
	}
	view, err = view.Project(e.ext.Fields)
	if err != nil {
		return result{}, err
	}
	if e.ext.Kind == RestoreVersion {
		return e.restoreVersion(r, view)
	}
	q, err := historyQuery(r.URL.RawQuery, e.ext.Kind)
	if err != nil {
		return result{}, err
	}
	switch e.ext.Kind {
	case History:
		page, err := view.ListBounded(r.Context(), q.Get("cursor"), e.publication.PageSize)
		if err != nil {
			return result{}, err
		}
		out := historyPage{Entries: make([]historyEntry, 0, len(page.Entries)), Revision: page.Revision, Next: page.Next}
		for _, row := range page.Entries {
			out.Entries = append(out.Entries, historyEntry{ID: row.ID, Version: row.Version, Changes: e.historyChanges(row.Changes)})
		}
		return result{status: http.StatusOK, body: out}, nil
	case Compare:
		changes, err := view.Compare(r.Context(), q.Get("from"), q.Get("to"))
		if err != nil {
			return result{}, err
		}
		return result{status: http.StatusOK, body: map[string]any{"changes": e.historyChanges(changes)}}, nil
	default:
		return result{}, resource.ErrForbidden
	}
}

func (e endpoint) restoreVersion(r *web.Request, view history.View) (result, error) {
	var cmd history.RestoreCommand
	if err := input(r, &cmd); err != nil {
		return result{}, err
	}
	if cmd.Version == "" || len(cmd.Fields) == 0 {
		return result{}, resource.ErrInvalidQuery
	}
	for _, key := range cmd.Fields {
		if !slices.Contains(e.ext.Fields, key) {
			return result{}, &resource.ValidationError{}
		}
	}
	revision, err := precondition(r, cmd.Revision)
	if err != nil {
		return result{}, err
	}
	cmd.Revision = revision
	saved, err := view.Restore(r.Context(), cmd)
	if err != nil {
		return result{}, err
	}
	return result{status: http.StatusOK, body: receipt{ID: saved.Record.ID, Revision: saved.Record.Revision}}, nil
}
