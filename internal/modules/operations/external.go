package operations

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gratiflow/flint-go/internal/identifier"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
)

// ExternalActor is selected by Flint's operation policy and Scope.Current.
// The partition is empty for panels without a scope adapter.
type ExternalActor struct {
	Principal panel.Principal
	Partition string
}

func (o operationOwner) externalActor() ExternalActor {
	return ExternalActor{Principal: o.principal, Partition: o.partition}
}

// ExternalSource connects one host service to the personal web center.
// ID must be a unique, stable module key (up to 64 bytes). Register at most
// eight sources. Authorize and List are required. Return resource.ErrForbidden
// for an invisible source. Other read errors mark the result incomplete.
//
// Filter all reads, counts and writes by the supplied actor and current policy.
// Read is required for either optional command. It must load the current item
// and its grants by private ID. The host command must atomically recheck access
// and state, perform the transition and return nil only on confirmed success.
// Execution, idempotency and recovery remain with the host.
type ExternalSource struct {
	ID        string
	Authorize func(context.Context, ExternalActor) error
	List      func(context.Context, ExternalActor, ExternalQuery) (ExternalPage, error)
	Read      func(ctx context.Context, actor ExternalActor, id string) (ExternalOperation, error)
	Cancel    func(ctx context.Context, actor ExternalActor, id string) error
	Retry     func(ctx context.Context, actor ExternalActor, id string) error
}

// ExternalQuery requests the first Limit matching rows ordered by CreatedAt
// descending, then ID descending (byte order). Return fewer only at the end.
// A zero Before starts at the newest row. Otherwise return strictly earlier
// times or, on a tie, IDs smaller than BeforeID. Limit zero requests counts
// only and must return no items.
type ExternalQuery struct {
	Before   time.Time
	BeforeID string
	Limit    int
}

// Includes checks the exclusive paging boundary for a host row.
func (q ExternalQuery) Includes(createdAt time.Time, id string) bool {
	return q.Before.IsZero() || createdAt.Before(q.Before) || createdAt.Equal(q.Before) && id < q.BeforeID
}

// ExternalPage includes all visible queued/running and unread counts,
// independent of the current window.
type ExternalPage struct {
	Items          []ExternalOperation
	Active, Unread int
}

// ExternalOperation describes one personal job. ID (up to 128 bytes) and
// CreatedAt are immutable. Never reuse an ID for a different job. Supply only
// display-safe text and a currently authorized panel document in DetailURL.
// Use a registered static GET destination (hidden navigation is allowed)
// and a query or fragment for the selection. Check access again at the
// destination. CanCancel applies to queued or running jobs and CanRetry
// to failed jobs, subject to the source callbacks.
type ExternalOperation struct {
	ID, Title           string
	Titles              map[string]string
	CreatedAt           time.Time
	Status              string
	Processed           int
	Total               *int
	Unread              bool
	DetailURL           string
	CanCancel, CanRetry bool
}

const (
	maxExternalSources = 8
	externalKind       = "external"
	externalCancel     = "cancel"
	externalRetry      = "retry"
)

func validateExternalSources(sources []ExternalSource) error {
	if len(sources) > maxExternalSources {
		return errors.New("flint: operations accept at most eight external sources")
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if len(source.ID) > 64 || !identifier.Module.MatchString(source.ID) || seen[source.ID] ||
			source.Authorize == nil || source.List == nil {
			return errors.New("flint: external operations require a unique source ID, Authorize and List")
		}
		if (source.Cancel != nil || source.Retry != nil) && source.Read == nil {
			return errors.New("flint: external operation commands require Read")
		}
		seen[source.ID] = true
	}
	return nil
}

func (s ExternalSource) command(action string) func(context.Context, ExternalActor, string) error {
	switch action {
	case externalCancel:
		return s.Cancel
	case externalRetry:
		return s.Retry
	}
	return nil
}

func (item ExternalOperation) allows(action string) bool {
	return action == externalCancel && item.CanCancel && (item.Status == OperationQueued || item.Status == OperationRunning) ||
		action == externalRetry && item.CanRetry && item.Status == OperationFailed
}

func externalText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != "" &&
		!strings.ContainsFunc(value, unicode.IsControl)
}

func externalNumber(n int) bool {
	// Keep aggregate counts and progress exactly representable in both clients.
	return n >= 0 && int64(n) <= 1<<53-1
}

func (item ExternalOperation) valid() bool {
	if !externalText(item.ID, 128) || !externalText(item.Title, 512) || len(item.Titles) > 32 ||
		!externalNumber(item.Processed) || item.Total != nil && (!externalNumber(*item.Total) || *item.Total < item.Processed) {
		return false
	}
	// Native ordering uses the nonnegative Unix nanoseconds in operationID.
	if item.CreatedAt.Before(time.Unix(0, 0)) || item.CreatedAt.After(time.Unix(0, math.MaxInt64)) {
		return false
	}
	for lang, title := range item.Titles {
		if !externalText(lang, 32) || !externalText(title, 512) {
			return false
		}
	}
	return dismissibleOperation(item.Status) || item.Status == OperationQueued || item.Status == OperationRunning
}

func (page ExternalPage) valid(q ExternalQuery) bool {
	if len(page.Items) > q.Limit || !externalNumber(page.Active) || !externalNumber(page.Unread) {
		return false
	}
	complete := q.Before.IsZero() && len(page.Items) < q.Limit
	seen := make(map[string]bool, len(page.Items))
	var active, unread int
	for _, item := range page.Items {
		if !item.valid() || seen[item.ID] || !q.Includes(item.CreatedAt, item.ID) {
			return false
		}
		seen[item.ID] = true
		q.Before, q.BeforeID = item.CreatedAt.UTC(), item.ID
		if item.Status == OperationQueued || item.Status == OperationRunning {
			active++
		}
		if item.Unread {
			unread++
		}
	}
	// A short first window includes every visible job. Later windows and
	// counts-only requests may include totals for rows outside this page.
	if complete {
		return page.Active == active && page.Unread == unread
	}
	return page.Active >= active && page.Unread >= unread
}

type centerCounts struct {
	active, unread int
	partial        bool
}

func (counts *centerCounts) read(
	ctx context.Context, source ExternalSource, actor ExternalActor, query ExternalQuery,
) []ExternalOperation {
	if ctx.Err() != nil {
		counts.partial = true
		return nil
	}
	var page ExternalPage
	err := source.Authorize(ctx, actor)
	if err == nil && ctx.Err() == nil {
		page, err = source.List(ctx, actor, query)
	}
	if panelweb.UnavailableOwner(err) && !errors.Is(err, rbac.ErrUnavailable) {
		return nil
	}
	if err != nil || ctx.Err() != nil || !page.valid(query) ||
		!externalNumber(counts.active+page.Active) || !externalNumber(counts.unread+page.Unread) {
		counts.partial = true
		return nil
	}
	counts.active += page.Active
	counts.unread += page.Unread
	return page.Items
}
