package operations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

func TestExternalRegistration(t *testing.T) {
	host := Host{HasAuthPolicy: func() bool { return true }}
	report := windowSource(t, "report", 1, time.Unix(1, 0))
	cancel := func(context.Context, ExternalActor, string) error { return nil }
	read := func(_ context.Context, _ ExternalActor, id string) (ExternalOperation, error) {
		return externalFixture(id), nil
	}
	bind := func(sources ...ExternalSource) ([]panelweb.Route, error) {
		m, _, err := Bind(Module(Config{ExternalSources: sources}), host, nil)
		return m.Routes, err
	}
	for name, broken := range map[string]func(*ExternalSource){
		"id":     func(s *ExternalSource) { s.ID = "x/y" },
		"empty":  func(s *ExternalSource) { s.ID = "" },
		"length": func(s *ExternalSource) { s.ID = strings.Repeat("x", 65) },
		"policy": func(s *ExternalSource) { s.Authorize = nil },
		"list":   func(s *ExternalSource) { s.List = nil },
		"cancel": func(s *ExternalSource) { s.Cancel = cancel },
		"retry":  func(s *ExternalSource) { s.Retry = cancel },
	} {
		source := report
		broken(&source)
		if _, err := bind(source); err == nil {
			t.Errorf("accepted invalid %s", name)
		}
	}
	if _, err := bind(report, report); err == nil {
		t.Error("accepted duplicate provider")
	}
	sources := make([]ExternalSource, 9)
	for i := range sources {
		sources[i] = report
		sources[i].ID = fmt.Sprintf("report%d", i)
	}
	if _, err := bind(sources...); err == nil {
		t.Error("accepted unbounded provider count")
	}
	original, err := bind()
	if err != nil {
		t.Fatal(err)
	}
	without, err := bind(sources[:8]...)
	if err != nil || len(without) != len(original) || panelweb.RoutePreparation(original[0]) != nil {
		t.Fatalf("read-only registration changed routes: %d / %d, %v", len(without), len(original), err)
	}
	sources[0].Cancel, sources[0].Read = cancel, read
	module := Module(Config{ExternalSources: sources[:1]})
	sources[0] = ExternalSource{}
	bound, _, err := Bind(module, host, nil)
	if err != nil || len(bound.Routes) != len(original)+1 {
		t.Fatalf("registration changed after Module: %v", err)
	}
	command := bound.Routes[len(original)]
	if command.Method != http.MethodPost || command.Path != "/operations/{id}/cancel" || !panelweb.IsAPIRoute(command) {
		t.Fatalf("unexpected command route: %+v", command)
	}
}

func TestExternalDetailRequiresAuthorizedDocument(t *testing.T) {
	const base = "/team/ops"
	page := centerRequest{
		document: func(path string) string {
			if path == base+"/sync/cancel" {
				return ""
			}
			return path
		},
		available: map[string]panelweb.NavigationItem{
			"report": {URL: base + "/report"}, "action": {URL: base + "/sync/cancel"},
			"sibling": {URL: base + "2/report"}, "outside": {URL: "/report"},
			"group": {URL: base + "/fake", Group: true},
		},
	}
	for _, good := range []string{base + "/report", base + "/report?item=17#detail"} {
		if got := page.detailURL(base, good); got != good {
			t.Errorf("authorized nested destination %q = %q", good, got)
		}
	}
	if page.detailURL("/", "/report") == "" {
		t.Error("root mount rejected")
	}
	for _, bad := range []string{
		"/report", base + "2/report", base + "/secret", base + "/sync/cancel", base + "/fake",
		"https://host/team/ops/report", "//host/team/ops/report", "javascript:alert(1)", base + "/report\n",
		base + "/%72eport", base + "/%2Freport", base + "/a/../report", base + "/%2e%2e/report",
		base + "/%252e%252e/report", base + "/a\\report", base + "/report%00", base + "/%zz", base + "//report",
		base + "/report?" + strings.Repeat("a", 2048),
	} {
		if got := page.detailURL(base, bad); got != "" {
			t.Errorf("unsafe detail %q emitted", got)
		}
	}
}

func TestExternalActionGrants(t *testing.T) {
	for _, status := range []string{"queued", "running", "failed", "expired", "ready", "", "retry"} {
		for _, grant := range []bool{false, true} {
			item := ExternalOperation{Status: status, CanCancel: grant, CanRetry: grant}
			if item.allows("cancel") != (grant && (status == "queued" || status == "running")) ||
				item.allows("retry") != (grant && status == "failed") || item.allows("read") {
				t.Errorf("incorrect controls for %q with grant=%t", status, grant)
			}
		}
	}
}

type restrictedOperations struct{ accesscheck.Decision }

func (restrictedOperations) AllowsMutation() bool { return false }

func TestExternalReadOnlyRequestsDoNotReachSources(t *testing.T) {
	ctx := panel.WithPrincipal(t.Context(), panel.Principal{Namespace: "staff", Subject: "owner"})
	ctx = accesscheck.Bind(ctx, restrictedOperations{})
	source := ExternalSource{ID: "report", Authorize: func(context.Context, ExternalActor) error {
		t.Fatal("read-only request reached host policy")
		return nil
	}}
	p := Service{
		cfg:  Config{ExternalSources: []ExternalSource{source}},
		host: Host{CheckApp: func(context.Context) bool { return true }},
	}
	r := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin", nil))
	state := &panelweb.PanelState{}
	if err := p.shareOperations(r, state); err != nil || state.Props[panelweb.OperationCenterProp] != nil {
		t.Fatalf("read-only summary: %v, %v", state.Props, err)
	}
	if got := p.operationsIndex(r); got.Status != http.StatusForbidden {
		t.Fatalf("read-only operations list: %d", got.Status)
	}
	post := web.NewRequest(httptest.NewRequestWithContext(ctx, http.MethodPost, "/admin/operations/id/cancel", nil))
	if got := p.externalCommand("cancel")(post); got.Status != http.StatusForbidden {
		t.Fatalf("read-only cancel: %d", got.Status)
	}
}

func TestExternalRetryInterruptedBeforeWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	current := externalFixture("sync-1")
	current.Status, current.CanRetry = OperationFailed, true
	token := externalToken{
		Action: "retry", Status: OperationFailed,
		Position: operationPosition{Time: current.CreatedAt.UnixNano(), ID: current.ID, Source: "sync"},
	}
	writes := 0
	source := ExternalSource{
		ID: "sync", Authorize: allowExternal,
		Read: func(context.Context, ExternalActor, string) (ExternalOperation, error) {
			cancel()
			return current, nil
		},
		Retry: func(context.Context, ExternalActor, string) error {
			writes++
			current.Status = OperationQueued
			return errors.New("host lost the response after scheduling")
		},
	}
	if err := source.dispatch(ctx, ExternalActor{}, token); !errors.Is(err, context.Canceled) || writes != 0 {
		t.Fatalf("canceled read dispatched: err=%v writes=%d", err, writes)
	}
	if err := source.dispatch(t.Context(), ExternalActor{}, token); err == nil || writes != 1 || current.Status != OperationQueued {
		t.Fatalf("uncertain retry: err=%v writes=%d status=%s", err, writes, current.Status)
	}
	if err := source.dispatch(t.Context(), ExternalActor{}, token); !errors.Is(err, ErrOperationConflict) || writes != 1 {
		t.Fatalf("replayed uncertain retry: err=%v writes=%d", err, writes)
	}
}

func TestExternalDispatchRechecksHostState(t *testing.T) {
	actor := ExternalActor{Principal: panel.Principal{Namespace: "staff", Subject: "owner"}, Partition: "north"}
	original := externalFixture("private-id")
	current := original
	writes, reads := 0, 0
	var policy, failure error
	checkActor := func(got ExternalActor, id string) {
		t.Helper()
		if got != actor || id != original.ID {
			t.Fatalf("wrong dispatch actor %+v, id %q", got, id)
		}
	}
	report := ExternalSource{
		ID: "report",
		Authorize: func(_ context.Context, got ExternalActor) error {
			checkActor(got, original.ID)
			return policy
		},
		Read: func(_ context.Context, got ExternalActor, id string) (ExternalOperation, error) {
			checkActor(got, id)
			reads++
			return current, failure
		},
		Cancel: func(_ context.Context, got ExternalActor, id string) error {
			checkActor(got, id)
			writes++
			current.Status = OperationFailed
			return nil
		},
	}
	token := externalToken{
		Action: "cancel", Status: original.Status,
		Position: operationPosition{Time: original.CreatedAt.UnixNano(), ID: original.ID, Source: report.ID},
	}
	reject := func(ctx context.Context, want error, wantReads int) {
		t.Helper()
		before := reads
		if err := report.dispatch(ctx, actor, token); !errors.Is(err, want) || writes != 0 || reads-before != wantReads {
			t.Fatalf("rejection: err=%v reads=%d writes=%d", err, reads-before, writes)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	reject(canceled, context.Canceled, 0)
	token.Action = "retry"
	reject(t.Context(), resource.ErrForbidden, 0)
	token.Action = "cancel"
	policy = resource.ErrForbidden
	reject(t.Context(), resource.ErrForbidden, 0)
	policy, failure = nil, resource.ErrNotFound
	reject(t.Context(), resource.ErrNotFound, 1)
	failure = nil
	current.CanCancel = false
	reject(t.Context(), resource.ErrForbidden, 1)
	current = original
	current.ID = "other"
	reject(t.Context(), ErrOperationConflict, 1)
	current = original
	current.CreatedAt = original.CreatedAt.Add(time.Nanosecond)
	reject(t.Context(), ErrOperationConflict, 1)
	current = original
	current.Status = OperationReady
	reject(t.Context(), ErrOperationConflict, 1)
	current = original
	if err := report.dispatch(t.Context(), actor, token); err != nil || current.Status != OperationFailed || writes != 1 {
		t.Fatalf("cancel: %v, state=%+v writes=%d", err, current, writes)
	}
	if err := report.dispatch(t.Context(), actor, token); !errors.Is(err, ErrOperationConflict) || writes != 1 {
		t.Fatalf("replayed cancel: %v, writes=%d", err, writes)
	}
}
