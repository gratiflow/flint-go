package main

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource"
	"github.com/gratiflow/flint-go/resource/fields"
)

const archivePath = "/admin/tickets/collection-actions/archive"

// Exercise the real callback with a verified selection and attempt. This
// isolated panel has a single operator and no role directory.
func archiveRequest(t *testing.T, action flint.CollectionAction) (*laraveltest.Client, map[string]any) {
	t.Helper()
	action.Permission = ""
	panel := flint.New(flint.Config{
		ClientFS: consumerClientFS(flint.React), Authorize: allowPanel,
		ResolvePrincipal: func(*web.Request) (flint.Principal, bool, error) {
			return flint.Principal{Namespace: "consumer", Subject: "owner"}, true, nil
		},
	}, flint.CRUD(flint.Model(flint.Resource[Ticket]{
		Key: "tickets", Title: "Tickets", Concurrency: flint.Revision("revision"),
		Scope: flint.AllRows[Ticket], Authorize: func(context.Context, resource.Operation, *Ticket) error { return nil },
		Fields:            []flint.Field{fields.Text("queue", "Queue", fields.Filterable())},
		CollectionActions: []flint.CollectionAction{action},
	})))
	client := openConsumer(t, panel, []db.Migration{
		{Name: "2026_12_15_200000_create_tickets", Run: createTickets},
		{Name: "2026_12_18_200000_create_archive_receipts", Run: createArchiveReceipts},
	})
	if err := seedTickets(client.Context()); err != nil {
		t.Fatal(err)
	}
	token := client.Get("/admin/tickets?filter.queue=inbox").AssertOK().Prop[string]("collectionActions.0.context")
	selection := map[string]string{"mode": "filtered", "context": token}
	plan := client.PostJSON(archivePath, map[string]any{"phase": "plan", "selection": selection}).
		AssertOK().AssertJSONPath("summary", "Tickets to archive: 10").JSON[map[string]any]()
	return client, map[string]any{
		"phase": "apply", "selection": selection, "requestId": plan["requestId"], "confirmation": plan["confirmation"],
	}
}

func checkArchive(t *testing.T, ctx context.Context, queue string, revision int64, receipts int) {
	t.Helper()
	rows, err := db.Table("tickets").OrderBy("id").Get[Ticket](ctx)
	if err != nil || len(rows) != 10 {
		t.Fatalf("read tickets: %d rows, %v", len(rows), err)
	}
	for i, row := range rows {
		if row.ID != int64(i+1) || row.Queue != queue || row.Revision != revision {
			t.Fatalf("unexpected ticket after archive: %+v", row)
		}
	}
	count, err := db.Table("archive_receipts").Count(ctx)
	if err != nil || count != receipts {
		t.Fatalf("receipts = %d, %v, want %d", count, err, receipts)
	}
}

func TestConsumerArchiveRollback(t *testing.T) {
	t.Parallel()
	client, payload := archiveRequest(t, archiveTickets())
	ctx := client.Context()
	// Invalidate the last checked revision only after the first actual write.
	// This forces the late compare-and-swap failure inside the transaction.
	if _, err := db.Exec(ctx, `CREATE TRIGGER stale_ticket AFTER UPDATE OF queue ON tickets
		WHEN NEW.id = 1 BEGIN UPDATE tickets SET revision = revision + 1 WHERE id = 10; END`); err != nil {
		t.Fatal(err)
	}
	client.PostJSON(archivePath, payload).AssertConflict()
	checkArchive(t, ctx, "inbox", 1, 0)
	if _, err := db.Exec(ctx, "DROP TRIGGER stale_ticket"); err != nil {
		t.Fatal(err)
	}
	client.PostJSON(archivePath, payload).AssertOK().AssertJSONPath("effect.notice", "Archived tickets: 10")
	checkArchive(t, ctx, "archive", 2, 1)
}

func TestConsumerArchiveConcurrentDuplicate(t *testing.T) {
	t.Parallel()
	// Both requests must miss LookupResult and finish selection before the
	// first insert. A sequential replay would never exercise the unique key.
	ready := make(chan struct{})
	var attempts, duplicates atomic.Int32
	action := archiveTickets()
	action.Apply = func(ctx context.Context, in flint.CollectionInput) (flint.ActionEffect, error) {
		if attempts.Add(1) == 2 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			return flint.ActionEffect{}, context.DeadlineExceeded
		}
		effect, err := applyArchive(ctx, in)
		if db.IsUniqueViolation(err) {
			duplicates.Add(1)
		}
		return effect, err
	}
	client, payload := archiveRequest(t, action)
	var statuses [2]int
	var pair sync.WaitGroup
	for i := range statuses {
		pair.Go(func() { statuses[i] = client.PostJSON(archivePath, payload).Status })
	}
	pair.Wait()
	slices.Sort(statuses[:])
	if statuses[0] != http.StatusOK || statuses[1] < 400 || duplicates.Load() != 1 {
		t.Fatalf("parallel statuses %v, unique violations %d", statuses, duplicates.Load())
	}
	checkArchive(t, client.Context(), "archive", 2, 1)
	client.PostJSON(archivePath, payload).AssertOK().AssertJSONPath("effect.notice", "Archived tickets: 10")
	if attempts.Load() != 2 {
		t.Fatalf("replayed the write instead of the receipt: %d attempts", attempts.Load())
	}
	checkArchive(t, client.Context(), "archive", 2, 1)
}
