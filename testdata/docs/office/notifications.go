package office

import (
	"context"

	"go.laravel.com/lang"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/inbox"
)

// ExportReady runs after the worker commits its result. The application
// verifies the recipient and reads the stable export ID from its own job.
func ExportReady(ctx context.Context, panel *flint.Panel, recipient flint.Principal, exportID string) error {
	return panel.Inbox().Notify(flint.WithPrincipal(ctx, recipient), inbox.Message{
		IdempotencyKey: "posts.export." + exportID,
		Kind:           "posts.export.ready",
		Title:          "Post export ready",
		Message:        "Open your exports to download the file.",
	})
}

// ShipmentReady uses the recipient's language for both lines. The host
// has checked that the employee may view this order.
func ShipmentReady(ctx context.Context, panel *flint.Panel, recipient flint.Principal, orderID string) error {
	delivery := panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
		return inbox.Text{
			Title: lang.Get(to, "Order shipped"),
			Message: lang.Get(to, "Order #:id is on its way.", "id", orderID),
		}, nil
	})
	return delivery.Notify(flint.WithPrincipal(ctx, recipient), inbox.Message{
		IdempotencyKey: "orders.shipped." + orderID,
		Kind: "orders.shipped",
	})
}
