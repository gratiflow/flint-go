package bootstrap

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

func demoPersonalJobs() []operations.ExternalSource {
	return []operations.ExternalSource{
		demoJobSource(demoOrdersKey, operations.ExternalOperation{
			Title: "Daily order report", Titles: orderRU("Ежедневный отчёт по заказам"),
			Status: operations.Queued, CanCancel: true,
		}, func(ctx context.Context) error {
			if err := flint.CheckPermission(ctx, flint.ResourcePermission(demoOrdersKey, resource.List)); err != nil {
				return err
			}
			if err := checkCatalogChoices(ctx); err != nil {
				return err
			}
			return flint.CheckPermission(ctx, flint.ResourcePermission(demoOrdersKey, resource.Export))
		}),
		demoJobSource(productsResource, operations.ExternalOperation{
			Title: "Inventory sync", Titles: orderRU("Синхронизация остатков"),
			Status: operations.Failed, CanRetry: true, Processed: 3, Total: new(5),
		}, func(ctx context.Context) error {
			if err := flint.CheckPermission(ctx, flint.ResourcePermission(productsResource, resource.List)); err != nil {
				return err
			}
			return flint.CheckPermission(ctx, flint.ResourcePermission(productsResource, resource.Import))
		}),
	}
}

// Each eligible actor starts with one example job per source. Only commands
// write state. A real host would use its queue or provider's conditional write.
func demoJobSource(key string, job operations.ExternalOperation, check func(context.Context) error) operations.ExternalSource {
	job.CreatedAt = time.Now().UTC()
	job.ID = job.CreatedAt.Format(time.RFC3339Nano)
	var mu sync.Mutex
	finished := make(map[operations.ExternalActor]bool)
	authorize := func(ctx context.Context, actor operations.ExternalActor) error {
		if principal, ok := flint.PrincipalFrom(ctx); !ok || principal != actor.Principal {
			return resource.ErrForbidden
		}
		return check(ctx)
	}
	read := func(ctx context.Context, actor operations.ExternalActor, id string) (operations.ExternalOperation, error) {
		if err := authorize(ctx, actor); err != nil {
			return operations.ExternalOperation{}, err
		}
		mu.Lock()
		done := finished[actor]
		mu.Unlock()
		if id != job.ID || done && job.CanCancel {
			return operations.ExternalOperation{}, resource.ErrNotFound
		}
		item := job
		item.DetailURL = flint.PanelURLFromContext(ctx, "/"+key)
		if done {
			item.Status, item.CanRetry = operations.Ready, false
			if item.Total != nil {
				item.Processed = *item.Total
			}
		}
		return item, nil
	}
	source := operations.ExternalSource{
		ID: key, Authorize: authorize, Read: read,
		List: func(ctx context.Context, actor operations.ExternalActor, q operations.ExternalQuery) (operations.ExternalPage, error) {
			item, err := read(ctx, actor, job.ID)
			if errors.Is(err, resource.ErrNotFound) {
				return operations.ExternalPage{}, nil // The report was cancelled.
			}
			if err != nil {
				return operations.ExternalPage{}, err
			}
			return demoJobPage(item, q), nil
		},
	}
	finish := func(ctx context.Context, actor operations.ExternalActor, id string) error {
		mu.Lock()
		defer mu.Unlock()
		if err := authorize(ctx, actor); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if id != job.ID || finished[actor] {
			return resource.ErrNotFound
		}
		finished[actor] = true
		return nil
	}
	if job.CanCancel {
		source.Cancel = finish
	} else if job.CanRetry {
		source.Retry = finish
	}
	return source
}

func demoJobPage(item operations.ExternalOperation, q operations.ExternalQuery) operations.ExternalPage {
	var page operations.ExternalPage
	if item.Status == operations.Queued || item.Status == operations.Running {
		page.Active = 1
	}
	if item.Unread {
		page.Unread = 1
	}
	if q.Limit > 0 && q.Includes(item.CreatedAt, item.ID) {
		page.Items = []operations.ExternalOperation{item}
	}
	return page
}
