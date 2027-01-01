package history //nolint:testpackage // Exercise the projection after authorization, without a database.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	audit "github.com/assurrussa/laravel-go-audit"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

type intakeLog struct {
	queries []laravelmodel.HistoryQuery
	events  []laravelmodel.ExternalHistoryEntry
}

func (s *intakeLog) List(_ context.Context, q laravelmodel.HistoryQuery) (laravelmodel.ExternalHistoryPage, error) {
	s.queries = append(s.queries, q)
	if q.Cursor == "" {
		return laravelmodel.ExternalHistoryPage{Entries: s.events[:2], Next: "next+1"}, nil
	}
	return laravelmodel.ExternalHistoryPage{Entries: s.events[2:]}, nil
}

func (s *intakeLog) Find(_ context.Context, key, record, version string) (laravelmodel.ExternalHistoryEntry, error) {
	for _, entry := range s.events {
		if key == "tickets" && record == "7" && entry.ID == version {
			return entry, nil
		}
	}
	return laravelmodel.ExternalHistoryEntry{}, resource.ErrNotFound
}

func intakeView() (View, *intakeLog) {
	log := &intakeLog{events: []laravelmodel.ExternalHistoryEntry{
		{
			ID: "routed", Scope: "team/2", Actor: "worker/router", Source: "queue",
			Before: map[string]any{"queue": "inbox", "subject": "old", "note": "draft", "extra": "old"},
			After:  map[string]any{"queue": "billing", "subject": "new", "note": "private", "extra": "new"},
			Masked: []string{"note"},
		},
		{
			ID: "other", Scope: "team/1", Actor: "worker/other", CompleteSnapshot: true,
			After: map[string]any{"queue": "other"},
		},
		{
			ID: "created", Scope: "team/2", Actor: "customer/3", Source: "api", CompleteSnapshot: true,
			After: map[string]any{"queue": "inbox", "subject": "private", "note": "public", "extra": "private"},
		},
	}}
	return View{
		external: log, finder: log, subject: audit.Subject("tickets", "7"),
		access: laravelmodel.HistoryAccess{
			Scope: "team/2", Revision: "2", Fields: []string{"queue", "subject", "note"},
			Masked: []string{"subject"}, Restorable: []string{"queue"}, Current: map[string]any{"queue": "billing"},
			FieldsInfo: []resource.Field{
				{Key: "queue", Label: "Queue", Read: true},
				{Key: "subject", Read: true},
				{Key: "note", Label: "Note", Read: true},
				{Key: "extra", Read: true},
			},
		},
	}, log
}

func TestExternalTimelineProjection(t *testing.T) {
	view, log := intakeView()
	ctx := t.Context()
	first, err := view.ListBounded(ctx, "", 2)
	if err != nil || len(first.Entries) != 1 || first.Next != "next+1" || first.Revision != "2" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	worker := first.Entries[0]
	route := Change{Key: "queue", Label: "Queue", Before: "inbox", After: "billing"}
	if worker.Actor != "worker/router" || worker.Source != "queue" || worker.RecordID != "7" ||
		worker.Version || !slices.Equal(worker.Changes, []Change{route}) {
		t.Fatalf("partial event = %+v", worker)
	}
	last, err := view.ListBounded(ctx, first.Next, 99)
	if err != nil || len(last.Entries) != 1 || last.Next != "" {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	customer := last.Entries[0]
	want := []Change{
		{Key: "queue", Label: "Queue", Before: "—", After: "inbox"},
		{Key: "note", Label: "Note", Before: "—", After: "public"},
	}
	if customer.Actor != "customer/3" || customer.Source != "api" || !customer.Version || !slices.Equal(customer.Changes, want) {
		t.Fatalf("complete event = %+v", customer)
	}
	if !slices.Equal(log.queries, []laravelmodel.HistoryQuery{
		{Resource: "tickets", RecordID: "7", Scope: "team/2", Limit: 2},
		{Resource: "tickets", RecordID: "7", Scope: "team/2", Cursor: "next+1", Limit: 20},
	}) {
		t.Fatalf("source queries = %+v", log.queries)
	}
	diff, err := view.Compare(ctx, "created", "routed")
	if err != nil || !slices.Equal(diff, []Change{route}) {
		t.Fatalf("comparison must apply both events' masks = %+v, %v", diff, err)
	}
	if _, err := view.Compare(ctx, "created", "other"); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("cross-scope comparison = %v", err)
	}
}

func TestExternalTimelineBounds(t *testing.T) {
	view, log := intakeView()
	for _, cursor := range []string{"next\n", strings.Repeat("x", 257)} {
		if _, err := view.ListCursor(t.Context(), cursor); !errors.Is(err, resource.ErrInvalidQuery) {
			t.Fatalf("invalid cursor = %v", err)
		}
	}
	if _, err := view.ListBounded(t.Context(), "", 0); !errors.Is(err, resource.ErrForbidden) || len(log.queries) != 0 {
		t.Fatalf("invalid inputs reached source = %+v, %v", log.queries, err)
	}
	if _, err := view.ListBounded(t.Context(), "", 1); err == nil {
		t.Fatal("accepted a page larger than the requested bound")
	}
}

func TestExternalTimelineRequiresCompleteScopedSnapshot(t *testing.T) {
	view, _ := intakeView()
	ctx := t.Context()
	for _, id := range []string{"routed", "other"} {
		if _, err := view.Preview(ctx, id); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("preview %s = %v", id, err)
		}
		cmd := RestoreCommand{Version: id, Revision: "2", Fields: []string{"queue"}}
		if _, err := view.Restore(ctx, cmd); !errors.Is(err, resource.ErrForbidden) {
			t.Fatalf("restore %s = %v", id, err)
		}
	}
	preview, err := view.Preview(ctx, "created")
	want := Change{Key: "queue", Label: "Queue", Before: "billing", After: "inbox"}
	if err != nil || preview.Revision != "2" || !slices.Equal(preview.Changes, []Change{want}) {
		t.Fatalf("complete preview = %+v, %v", preview, err)
	}
}
