package access

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
)

type administratorLifecycle interface {
	AdministratorTrashEnabled() bool
	ChangeAdministratorTrash(ctx context.Context, id, revision int64, restore bool) error
	UpdateAdministratorDisplayName(ctx context.Context, id int64, displayName string) error
}

func trashAdministrator(r *web.Request) *web.Response { return changeAdministratorTrash(r, false) }

func restoreAdministrator(r *web.Request) *web.Response { return changeAdministratorTrash(r, true) }

func renameAdministrator(r *web.Request) *web.Response {
	ctx := r.Context()
	lifecycle, ok := requestOperations(ctx).(administratorLifecycle)
	if !ok || !lifecycle.AdministratorTrashEnabled() || !accesscheck.AllowsMutation(ctx) {
		return accessResponseError(r, rbac.ErrDenied)
	}
	id, err := strconv.ParseInt(r.PathValue("administrator"), 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("administrator") {
		return web.Abort(http.StatusNotFound)
	}
	input, invalid := panelweb.ReadJSON[struct {
		DisplayName string `json:"displayName"`
		Values      struct {
			DisplayName string `json:"displayName"`
		} `json:"values"`
	}](r)
	if invalid != nil {
		return invalid
	}
	name := input.DisplayName
	if name == "" {
		name = input.Values.DisplayName
	}
	if err := lifecycle.UpdateAdministratorDisplayName(ctx, id, name); err != nil {
		if errors.Is(err, rbac.ErrInvalid) {
			return web.JSON(map[string]any{
				"errors": map[string]string{adminDisplayNameField: "Enter a valid display name (1–120 characters)."},
			}).WithStatus(http.StatusUnprocessableEntity)
		}
		if errors.Is(err, rbac.ErrConflict) {
			return panelweb.CodedResponseError(r, http.StatusConflict, "record_changed", "This record changed since you opened it.")
		}
		return accessResponseError(r, err)
	}
	return web.JSON(struct {
		Location     string                 `json:"location"`
		Notification *panelweb.Notification `json:"notification,omitempty"`
	}{
		Location:     panelweb.URL(panelweb.BasePath(ctx), AdministratorsPath),
		Notification: panelweb.Notice(r, "success", "Display name updated."),
	})
}

func changeAdministratorTrash(r *web.Request, restore bool) *web.Response {
	ctx := r.Context()
	lifecycle, ok := requestOperations(ctx).(administratorLifecycle)
	if !ok || !lifecycle.AdministratorTrashEnabled() || !accesscheck.AllowsMutation(ctx) {
		return accessResponseError(r, rbac.ErrDenied)
	}
	id, err := strconv.ParseInt(r.PathValue("administrator"), 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != r.PathValue("administrator") {
		return web.Abort(http.StatusNotFound)
	}
	input, invalid := panelweb.ReadJSON[struct {
		Revision string `json:"revision"`
	}](r)
	if invalid != nil {
		return invalid
	}
	revision, err := strconv.ParseInt(input.Revision, 10, 64)
	if err != nil || revision < 0 || strconv.FormatInt(revision, 10) != input.Revision {
		return panelweb.CodedResponseError(r, http.StatusBadRequest, "invalid_request", "Invalid panel request.")
	}
	if err := lifecycle.ChangeAdministratorTrash(ctx, id, revision, restore); err != nil {
		if errors.Is(err, rbac.ErrConflict) {
			return panelweb.CodedResponseError(r, http.StatusConflict, "record_changed", "This record changed since you opened it.")
		}
		return accessResponseError(r, err)
	}
	message := "Record moved to trash."
	if restore {
		message = "Record restored."
	}
	return web.JSON(struct {
		Location     string                 `json:"location"`
		Notification *panelweb.Notification `json:"notification,omitempty"`
	}{Location: panelweb.URL(panelweb.BasePath(ctx), AdministratorsPath), Notification: panelweb.Notice(r, "success", message)})
}
