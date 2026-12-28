package laravelmodel_test

import (
	"context"
	"sync/atomic"
	"testing"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/resource"
)

func TestActionDescriptorDatabases(t *testing.T) {
	resourceDatabases(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		var queries atomic.Int32
		conn, err := db.Open(db.Config{URL: dsn, Listener: func(context.Context, db.ExecutedQuery) { queries.Add(1) }}, driver)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		ctx := conn.Context(t.Context())
		for _, sql := range []string{
			"CREATE TABLE desk_tickets (id BIGINT PRIMARY KEY, revision BIGINT, status VARCHAR(32))",
			"INSERT INTO desk_tickets VALUES (0,1,'open'),(1,1,'open'),(2,1,'open'),(3,1,'closed'),(4,1,'open'),(5,2,'open')",
		} {
			if _, err := db.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
		p := &deskPolicy{}
		c := p.compile(t)
		refs := []resource.RevisionedID{{ID: "2", Revision: "1"}, {ID: "1", Revision: "1"}}
		assertDeskTargets(t, ctx, c, &queries, refs)
		assertDeskRollback(t, ctx, c, p, refs)
		assertOverlappingActions(t, ctx, refs)
	})
}
