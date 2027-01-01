package bootstrap

import (
	"context"
	"errors"
	"testing"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

func TestPersonalJobSources(t *testing.T) {
	t.Parallel()
	actor := operations.ExternalActor{Principal: flint.Principal{Namespace: "staff", Subject: "1"}, Partition: "east"}
	ctx := flint.WithPrincipal(t.Context(), actor.Principal)
	for _, source := range demoPersonalJobs() {
		page, err := source.List(ctx, actor, operations.ExternalQuery{Limit: 1})
		if err == nil || len(page.Items) != 0 || page.Active != 0 {
			t.Fatalf("expected a registered access decision for %s", source.ID)
		}
	}
	for key, item := range map[string]operations.ExternalOperation{
		demoOrdersKey:    {Status: operations.Queued, CanCancel: true},
		productsResource: {Status: operations.Failed, CanRetry: true, Processed: 3, Total: new(5)},
	} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			checkPersonalJobChange(t, actor, key, item)
		})
	}
}

func checkPersonalJobChange(t *testing.T, actor operations.ExternalActor, key string, item operations.ExternalOperation) {
	t.Helper()
	ctx := flint.WithPrincipal(t.Context(), actor.Principal)
	denied := false
	source := demoJobSource(key, item, func(context.Context) error {
		if denied {
			return resource.ErrForbidden
		}
		return nil
	})
	id := checkPersonalJobPage(t, ctx, source, actor, key)
	command := source.Cancel
	if key == productsResource {
		command = source.Retry
	}
	if command == nil || (source.Cancel != nil && source.Retry != nil) {
		t.Fatal("only the matching action should be declared")
	}
	otherUser := actor
	otherUser.Principal.Subject = "2"
	if err := command(ctx, otherUser, id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("mismatched principal: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := command(cancelled, actor, id); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
	denied = true
	if err := command(ctx, actor, id); !errors.Is(err, resource.ErrForbidden) {
		t.Fatalf("revoked grant: %v", err)
	}
	denied = false
	if err := command(ctx, actor, id); err != nil {
		t.Fatal(err)
	}
	if err := command(ctx, actor, id); !errors.Is(err, resource.ErrNotFound) {
		t.Fatalf("duplicate transition: %v", err)
	}
	checkOtherJobOwners(t, source, actor, otherUser, id, item.Status)
	result, err := source.Read(ctx, actor, id)
	if key == demoOrdersKey {
		if !errors.Is(err, resource.ErrNotFound) {
			t.Errorf("cancelled report: %+v, %v", result, err)
		}
	} else if err != nil || result.Status != operations.Ready || result.CanRetry || result.Processed != 5 {
		t.Errorf("completed sync: %+v, %v", result, err)
	}
}

func checkPersonalJobPage(
	t *testing.T, ctx context.Context, source operations.ExternalSource, actor operations.ExternalActor, key string,
) string {
	t.Helper()
	page, err := source.List(ctx, actor, operations.ExternalQuery{Limit: 1})
	wantActive := 0
	if key == demoOrdersKey {
		wantActive = 1
	}
	if err != nil || len(page.Items) != 1 || page.Active != wantActive || page.Unread != 0 {
		t.Fatalf("initial page: %+v, %v", page, err)
	}
	id := page.Items[0].ID
	for _, query := range []operations.ExternalQuery{
		{}, {Limit: 1, Before: page.Items[0].CreatedAt, BeforeID: id},
	} {
		window, err := source.List(ctx, actor, query)
		if err != nil || len(window.Items) != 0 || window.Active != page.Active {
			t.Fatalf("counts outside current window: %+v, %v", window, err)
		}
	}
	return id
}

func checkOtherJobOwners(
	t *testing.T, source operations.ExternalSource, actor, otherUser operations.ExternalActor, id, status string,
) {
	t.Helper()
	otherPartition := actor
	otherPartition.Partition = "west"
	for _, other := range []operations.ExternalActor{otherUser, otherPartition} {
		unchanged, err := source.Read(flint.WithPrincipal(t.Context(), other.Principal), other, id)
		if err != nil || unchanged.Status != status {
			t.Fatalf("another actor changed: %+v, %v", unchanged, err)
		}
	}
}
