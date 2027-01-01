package operations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

func allowExternal(context.Context, ExternalActor) error { return nil }

func externalFixture(id string) ExternalOperation {
	return ExternalOperation{
		ID: id, Title: "Personal report", CreatedAt: time.Unix(1, 5678),
		Status: OperationRunning, Processed: 3, CanCancel: true,
	}
}

func windowSource(t *testing.T, name string, n int, created time.Time) ExternalSource {
	t.Helper()
	return ExternalSource{
		ID: name, Authorize: allowExternal,
		List: func(_ context.Context, actor ExternalActor, q ExternalQuery) (ExternalPage, error) {
			if actor.Principal.Subject != "operator" || actor.Partition != "north" || q.Limit != 26 {
				t.Fatalf("unscoped or unbounded owner read: %+v, %+v", actor, q)
			}
			page := ExternalPage{Active: n, Unread: n / 2}
			for i := n; i > 0 && len(page.Items) < q.Limit; i-- {
				id := fmt.Sprintf("%03d", i)
				if !q.Before.IsZero() && (created.After(q.Before) || created.Equal(q.Before) && id >= q.BeforeID) {
					continue
				}
				item := externalFixture(id)
				item.CreatedAt = created
				item.Unread = i%2 == 0
				page.Items = append(page.Items, item)
			}
			return page, nil
		},
	}
}

// Simulate the native DB's "id < after ORDER BY id DESC" including its
// lookahead. No external record can be used as a native command or cursor.
func nativeWindow(native []Operation, after string) OperationPage {
	page := OperationPage{Active: len(native), Unread: 4}
	for _, op := range native {
		if after != "" && op.ID >= after {
			continue
		}
		if len(page.Items) == 25 {
			page.Next = page.Items[24].ID
			break
		}
		page.Items = append(page.Items, op)
	}
	return page
}

func TestExternalPagesKeepUnconsumedTies(t *testing.T) {
	// Force each of the three sources to start, fill, cross and end a page
	// at the same instant, in the opposite order from registration.
	sizes := []int{0, 1, 24, 25, 26, 51}
	for _, native := range sizes {
		for _, reports := range sizes {
			for _, syncs := range sizes {
				checkExternalPages(t, native, reports, syncs)
			}
		}
	}
}

func checkExternalPages(t *testing.T, n, reports, syncs int) {
	t.Helper()
	created := time.Unix(1700000000, 456789)
	owner := operationOwner{principal: panel.Principal{Namespace: "staff", Subject: "operator"}, partition: "north"}
	service := Service{cfg: Config{ExternalSources: []ExternalSource{
		windowSource(t, "sync", syncs, created), windowSource(t, "report", reports, created),
	}}}
	var native []Operation
	var want []string
	for i := n; i > 0; i-- {
		id := fmt.Sprintf("%016x%032x", created.UnixNano(), i)
		native = append(native, Operation{ID: id, CreatedAt: created.Truncate(time.Millisecond)})
		want = append(want, id)
	}
	for i := reports; i > 0; i-- {
		want = append(want, fmt.Sprintf("report%03d", i))
	}
	for i := syncs; i > 0; i-- {
		want = append(want, fmt.Sprintf("sync%03d", i))
	}

	var after operationPosition
	for {
		rows, counts, more, err := service.mergeOperations(t.Context(), owner, after, nativeWindow(native, after.nativeAfter()))
		if err != nil || len(rows) != min(25, len(want)) || more != (len(want) > 25) ||
			counts != (centerCounts{active: n + reports + syncs, unread: 4 + reports/2 + syncs/2}) {
			t.Fatalf("sizes %d/%d/%d after %+v: %d rows, more=%t counts=%+v err=%v", n, reports, syncs,
				after, len(rows), more, counts, err)
		}
		for _, row := range rows {
			after = row.position
			if got := after.Source + after.ID; got != want[0] {
				t.Fatalf("sizes %d/%d/%d: got %q, want %q", n, reports, syncs, got, want[0])
			}
			want = want[1:]
		}
		if !more {
			return
		}
	}
}

func TestExternalMixedNanosecondOrder(t *testing.T) {
	created := time.Unix(1700000000, 456789)
	service := Service{cfg: Config{ExternalSources: []ExternalSource{
		windowSource(t, "report", 24, created), windowSource(t, "sync", 2, created.Add(-time.Nanosecond)),
	}}}
	owner := operationOwner{principal: panel.Principal{Namespace: "staff", Subject: "operator"}, partition: "north"}
	newer := fmt.Sprintf("%016x%032x", created.UnixNano()+1, 1)
	older := fmt.Sprintf("%016x%032x", created.UnixNano()-2, 1)
	ms := created.Truncate(time.Millisecond)
	native := []Operation{{ID: newer, CreatedAt: ms}, {ID: older, CreatedAt: ms}}
	rows, _, more, err := service.mergeOperations(t.Context(), owner, operationPosition{}, nativeWindow(native, ""))
	if err != nil || !more || len(rows) != 25 || rows[0].position.ID != newer || rows[24].position.ID != "001" {
		t.Fatalf("first page: %+v, more %t, %v", rows, more, err)
	}
	after := rows[24].position
	rows, _, more, err = service.mergeOperations(t.Context(), owner, after, nativeWindow(native, after.nativeAfter()))
	if err != nil || more || len(rows) != 3 || rows[0].position.Source != "sync" || rows[2].position.ID != older {
		t.Fatalf("second page: %+v, more %t, %v", rows, more, err)
	}
}

func TestExternalProviderValidation(t *testing.T) {
	item := externalFixture("2")
	item.Unread = true
	limit := 3
	item.Total = &limit
	query := ExternalQuery{Before: item.CreatedAt, BeforeID: "3", Limit: 2}
	for _, n := range []int{127, 128, 129} {
		candidate := externalFixture(strings.Repeat("x", n))
		if candidate.valid() != (n <= 128) {
			t.Errorf("ID of %d bytes", n)
		}
	}
	valid := ExternalPage{Active: 2, Unread: 1, Items: []ExternalOperation{item, externalFixture("1")}}
	if !valid.valid(query) || !query.Includes(item.CreatedAt, "2") || query.Includes(item.CreatedAt, "3") {
		t.Fatal("valid same-time page lost its exclusive boundary")
	}
	cases := map[string]func(*ExternalPage){
		"id":        func(p *ExternalPage) { p.Items[0].ID = " " },
		"title":     func(p *ExternalPage) { p.Items[0].Title = strings.Repeat("a", 513) },
		"locale":    func(p *ExternalPage) { p.Items[0].Titles = map[string]string{"ru": "\xff"} },
		"epoch":     func(p *ExternalPage) { p.Items[0].CreatedAt = time.Time{} },
		"status":    func(p *ExternalPage) { p.Items[0].Status = "import" },
		"processed": func(p *ExternalPage) { p.Items[0].Processed = -1 },
		"total":     func(p *ExternalPage) { p.Items[0].Processed = 4 },
		"overflow":  func(p *ExternalPage) { p.Items = append(p.Items, externalFixture("0")) },
		"duplicate": func(p *ExternalPage) { p.Items[1].ID = "2" },
		"order":     func(p *ExternalPage) { slices.Reverse(p.Items) },
		"boundary":  func(p *ExternalPage) { p.Items[0].ID = "3" },
		"active":    func(p *ExternalPage) { p.Active = 1 },
		"unread":    func(p *ExternalPage) { p.Unread = 0 },
		"negative":  func(p *ExternalPage) { p.Active = -1 },
	}
	if strconv.IntSize == 64 {
		cases["outOfRange"] = func(p *ExternalPage) { p.Unread = int(^uint(0) >> 1) }
	}
	for name, damage := range cases {
		page := valid
		page.Items = slices.Clone(valid.Items)
		damage(&page)
		if page.valid(query) {
			t.Errorf("invalid %s accepted", name)
		}
	}
}

func TestExternalCountWindow(t *testing.T) {
	first := ExternalQuery{Limit: 2}
	item := externalFixture("active")
	for _, page := range []ExternalPage{
		{Active: 1},
		{Unread: 1},
		{Items: []ExternalOperation{item}, Active: 2},
		{Items: []ExternalOperation{item}, Active: 1, Unread: 1},
	} {
		if page.valid(first) {
			t.Errorf("complete window accepted contradictory counts: %+v", page)
		}
		if !page.valid(ExternalQuery{Limit: 2, Before: item.CreatedAt.Add(time.Second)}) {
			t.Errorf("later window lost totals across pages: %+v", page)
		}
	}
	if !(ExternalPage{Active: 3, Unread: 2}).valid(ExternalQuery{}) ||
		!(ExternalPage{Items: []ExternalOperation{item}, Active: 3}).valid(ExternalQuery{Limit: 1}) {
		t.Fatal("counts-only or full query incorrectly assumed the result was exhausted")
	}
}

func TestExternalPartialReadsAndRecovery(t *testing.T) {
	ctx := t.Context()
	owner := operationOwner{principal: panel.Principal{Namespace: "staff", Subject: "operator"}, partition: "north"}
	reports := windowSource(t, "report", 30, time.Unix(10, 0))
	var policy, failure error
	var calls int
	activeJobs := 99
	unavailable := ExternalSource{
		ID:        "sync",
		Authorize: func(context.Context, ExternalActor) error { return policy },
		List: func(context.Context, ExternalActor, ExternalQuery) (ExternalPage, error) {
			calls++
			return ExternalPage{Active: activeJobs, Items: []ExternalOperation{externalFixture("sync")}}, failure
		},
	}
	service := Service{cfg: Config{ExternalSources: []ExternalSource{unavailable, reports}}}
	check := func(partial bool, active, wantCalls int) {
		t.Helper()
		rows, counts, more, err := service.mergeOperations(ctx, owner, operationPosition{}, OperationPage{Active: 1})
		if err != nil || counts.partial != partial || len(rows) != 25 || more == partial ||
			counts.active != active || counts.unread != 15 || calls != wantCalls || rows[0].position.Source != "report" {
			t.Fatalf("counts %+v, more=%t calls=%d rows=%d err=%v", counts, more, calls, len(rows), err)
		}
	}
	policy = resource.ErrForbidden
	check(false, 31, 0)
	policy = rbac.ErrUnavailable
	check(true, 31, 0)
	policy, failure = nil, errors.New("private upstream error")
	check(true, 31, 1)
	failure = resource.ErrForbidden
	check(false, 31, 2)
	failure = nil
	check(true, 31, 3)
	activeJobs = 1
	check(false, 32, 4)

	counts := centerCounts{active: 1}
	if got := counts.read(ctx, unavailable, owner.externalActor(), ExternalQuery{}); got != nil ||
		!counts.partial || counts.active != 1 {
		t.Fatal("counts-only query accepted provider rows or their totals")
	}
}
