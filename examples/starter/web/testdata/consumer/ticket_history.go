package main

import (
	"context"
	"slices"
	"time"

	"github.com/gratiflow/flint-go/history"
	"github.com/gratiflow/flint-go/resource"
)

// The support desk has one intake archive, independent of the current routing
// queue. It contains partial events from before the tickets entered Flint.
const supportScope = "support"

type ticketHistory map[string][]history.ExternalEntry

func ticketIntake() ticketHistory {
	const success = "success"
	start := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	fields := func(queue, subject string) map[string]any {
		return map[string]any{"queue": queue, "subject": subject}
	}
	return ticketHistory{
		"1": {
			{
				ID: "routed-1", Scope: supportScope, Kind: "record.updated", CreatedAt: start.Add(time.Minute),
				Actor: "worker/router", Source: "queue", Outcome: success,
				Before: fields("unassigned", "Original message"),
				After:  fields("inbox", "Update billing address"),
			},
			{
				ID: "received-1", Scope: supportScope, Kind: "record.created", CreatedAt: start,
				Actor: "customer/7", Source: "api", Outcome: success,
				After: fields("unassigned", "Original message"),
			},
		},
		"3": {{
			ID: "received-3", Scope: supportScope, Kind: "record.created", CreatedAt: start.Add(time.Hour),
			Actor: "customer/19", Source: "api", Outcome: success,
			After: fields("inbox", "Refund request"),
		}},
	}
}

func (s ticketHistory) List(_ context.Context, q history.Query) (history.ExternalPage, error) {
	if q.Resource != "tickets" || q.Scope != supportScope {
		return history.ExternalPage{}, resource.ErrNotFound
	}
	if q.Limit < 1 {
		return history.ExternalPage{}, resource.ErrInvalidQuery
	}
	events := s[q.RecordID]
	if q.Cursor != "" {
		i := slices.IndexFunc(events, func(event history.ExternalEntry) bool { return event.ID == q.Cursor })
		if i < 0 || i+1 == len(events) {
			return history.ExternalPage{}, resource.ErrInvalidQuery
		}
		events = events[i+1:]
	}
	// One event per page keeps both actors reachable through the cursor in this small archive.
	n := min(1, q.Limit, len(events))
	page := history.ExternalPage{Entries: events[:n]}
	if n < len(events) {
		page.Next = events[n-1].ID
	}
	return page, nil
}
