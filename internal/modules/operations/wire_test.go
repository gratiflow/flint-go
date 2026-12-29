package operations_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/gratiflow/flint-go/internal/importing"
	"github.com/gratiflow/flint-go/internal/modules/operations"
	"github.com/gratiflow/flint-go/internal/panel"
	publicops "github.com/gratiflow/flint-go/operations"
	"github.com/gratiflow/flint-go/resource"
)

func TestOperationJobWireCompatibility(t *testing.T) {
	for name, job := range map[string]interface{ JobName() string }{
		"github.com/gratiflow/flint-go.BackgroundJob":      operations.BackgroundJob{ID: "legacy-id"},
		"github.com/gratiflow/flint-go.OperationNoticeJob": operations.OperationNoticeJob{ID: "legacy-id"},
	} {
		if got := job.JobName(); got != name {
			t.Errorf("job name = %q, want %q", got, name)
		}
		payload, err := json.Marshal(job)
		if err != nil || string(payload) != `{"id":"legacy-id"}` {
			t.Errorf("%s payload %s, error %v", name, payload, err)
		}
	}
}

func TestPersistedOperationHash(t *testing.T) {
	// SHA-256 of "2:ab1:c0:4:тё". Lengths are byte counts.
	const want = "4c0ac043e20bf0a14ccd6a8ac24a93e7cc51add3e86217a2429de527da7636eb"
	if got := panel.OperationHash("ab", "c", "", "тё"); got != want {
		t.Errorf("operation hash = %q, want %q", got, want)
	}
}

func TestUnavailableImportValidationOrder(t *testing.T) {
	lookups := 0
	checkApp := func(registered bool) func(context.Context) bool {
		return func(context.Context) bool {
			lookups++
			return registered
		}
	}
	foreign := checkApp(false)
	_, enabled, err := operations.Bind(operations.Module(operations.Config{}), operations.Host{
		HasAuthPolicy: func() bool { return true },
		CheckApp:      foreign,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		service *operations.Service
		want    error
	}{
		{"enabled/foreign", enabled, panel.ErrPanelNotRegistered},
		{"disabled/foreign", operations.Unavailable(foreign), panel.ErrPanelNotRegistered},
		{"disabled/registered", operations.Unavailable(checkApp(true)), panel.ErrOperationUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := lookups
			svc := operations.NewFacadeService(func() *operations.Service { return tc.service })
			_, err := svc.QueueImportPreview(t.Context(), "posts", publicops.QueueImportPreviewRequest{})
			if !errors.Is(err, resource.ErrInvalidQuery) {
				t.Fatalf("invalid preview: %v", err)
			}
			_, err = svc.QueueImportApply(t.Context(), "id", publicops.QueueImportApplyRequest{})
			if !errors.Is(err, importing.ErrInvalid) || !errors.Is(err, publicops.ErrInvalidImport) {
				t.Fatalf("unconfirmed import: %v", err)
			}
			if lookups != before {
				t.Fatal("invalid request reached application lookup")
			}
			req := publicops.QueueImportApplyRequest{IdempotencyKey: "retry", Confirmed: true}
			if _, err := svc.QueueImportApply(t.Context(), "id", req); !errors.Is(err, tc.want) {
				t.Fatalf("valid import: %v, want %v", err, tc.want)
			}
		})
	}
}
