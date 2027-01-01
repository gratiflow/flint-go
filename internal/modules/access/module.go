// Package access provides the built-in access management page.
package access

import (
	"context"
	"errors"
	"net/http"

	"go.laravel.com/auth"
	"go.laravel.com/inertia"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/internal/rbac"
	"github.com/gratiflow/flint-go/resource"
)

const (
	ID   = "flint.access"
	Path = "/access"
	Page = "Flint/Access"
)

type operations interface {
	CanManageAccess(ctx context.Context) error
	CanViewAccess(ctx context.Context) error
	CanViewAdministrators(ctx context.Context) error
	ReadAccess(ctx context.Context) (rbac.Snapshot, error)
	ChangeAccess(ctx context.Context, change rbac.Change) (uint64, error)
	AccessPermissions() []string
	AssignablePermissions() []string
	AssignablePermissionsFor(ctx context.Context, snapshot rbac.Snapshot) []string
	PermissionTemplates(assignable []string) []PermissionTemplate
	AccessWritable() bool
}

type operationsKey struct{}

// WithOperations binds the host panel's access operations to one request.
func WithOperations(r *web.Request, ops operations) *web.Request {
	return r.WithContext(context.WithValue(r.Context(), operationsKey{}, ops))
}

func requestOperations(ctx context.Context) operations {
	ops, _ := ctx.Value(operationsKey{}).(operations)
	return ops
}

// New installs the access management page for a panel with RBAC enabled.
func New() panelweb.Module {
	return panelweb.Module{
		ID:    ID,
		Pages: []string{Page},
		Routes: []panelweb.Route{
			{Method: http.MethodGet, ReadOnlyView: true, Path: Path, Page: Page, Destination: ID, Handler: readAccess},
			{Method: http.MethodPost, Path: Path, Destination: ID, Handler: changeAccess},
		},
		Navigation: []panelweb.Navigation{{
			ID: ID, Title: "Access", Titles: map[string]string{"ru": "Доступ"},
			Path: Path, Parent: panelweb.HomeDestination, Order: 950,
			Authorize: func(r *web.Request) error {
				ops := requestOperations(r.Context())
				if ops == nil {
					return resource.ErrForbidden
				}

				return ops.CanViewAccess(r.Context())
			},
		}},
	}
}

type accessCapabilities struct {
	CanViewRoles         bool `json:"canViewRoles"`
	CanManageRoles       bool `json:"canManageRoles"`
	CanViewMembers       bool `json:"canViewMembers"`
	CanCreateMembers     bool `json:"canCreateMembers"`
	CanDeleteMembers     bool `json:"canDeleteMembers"`
	CanManageAssignments bool `json:"canManageAssignments"`
}

type accessPageData struct {
	URL                   string               `json:"url"`
	Snapshot              rbac.Snapshot        `json:"snapshot"`
	Permissions           []string             `json:"permissions"`
	RegisteredPermissions []string             `json:"registeredPermissions"`
	PermissionTemplates   []PermissionTemplate `json:"permissionTemplates,omitempty"`
	Writable              bool                 `json:"writable"`
	Capabilities          accessCapabilities   `json:"capabilities"`
}

func computeAccessCapabilities(ctx context.Context, snapshot rbac.Snapshot, writable bool) accessCapabilities {
	principal, err := panelweb.VerifiedPrincipal(ctx)
	if err != nil {
		return accessCapabilities{}
	}
	index, err := rbac.NewIndex(snapshot)
	if err != nil {
		return accessCapabilities{}
	}
	full := index.Allows(principal, Manage)
	hasAssign := full || len(index.Grants(principal, AssignmentsManage)) > 0
	canManageRoles := writable && (full || index.Allows(principal, RolesManage))
	canCreateMembers := writable &&
		(full || index.Allows(principal, AdministratorsCreate) || index.Allows(principal, AdministratorsUpdate))
	canDeleteMembers := writable && (full || index.Allows(principal, AdministratorsDelete))
	canManageAssignments := writable && hasAssign
	canViewRoles := full || index.Allows(principal, RolesView) || index.Allows(principal, RolesManage) || hasAssign
	canViewMembers := full || hasAssign ||
		index.Allows(principal, AdministratorsView) || index.Allows(principal, AdministratorsCreate) ||
		index.Allows(principal, AdministratorsUpdate) || index.Allows(principal, AdministratorsDelete)
	return accessCapabilities{
		CanViewRoles:         canViewRoles,
		CanManageRoles:       canManageRoles,
		CanViewMembers:       canViewMembers,
		CanCreateMembers:     canCreateMembers,
		CanDeleteMembers:     canDeleteMembers,
		CanManageAssignments: canManageAssignments,
	}
}

func readAccess(r *web.Request) *web.Response {
	ops := requestOperations(r.Context())
	if ops == nil {
		return web.Abort(http.StatusServiceUnavailable)
	}

	snapshot, err := ops.ReadAccess(r.Context())
	if err != nil {
		return accessResponseError(r, err)
	}

	writable := accesscheck.AllowsMutation(r.Context()) && ops.AccessWritable()
	caps := computeAccessCapabilities(r.Context(), snapshot, writable)
	data := accessPageData{
		URL:                   panelweb.URL(panelweb.BasePath(r.Context()), Path),
		Snapshot:              snapshot,
		Permissions:           ops.AssignablePermissionsFor(r.Context(), snapshot),
		RegisteredPermissions: ops.AccessPermissions(),
		Writable:              writable,
		Capabilities:          caps,
	}
	if caps.CanManageRoles {
		data.PermissionTemplates = ops.PermissionTemplates(data.Permissions)
	}
	if r.ExpectsJSON() {
		return web.JSON(data)
	}

	return inertia.Render(Page, inertia.Props{"accessData": data})
}

type accessChangeRequest struct {
	rbac.Change
	ExpectedGeneration *uint64 `json:"expectedGeneration,string"`
}

func changeAccess(r *web.Request) *web.Response {
	ops := requestOperations(r.Context())
	if ops == nil {
		return web.Abort(http.StatusServiceUnavailable)
	}

	input, invalid := panelweb.ReadJSON[accessChangeRequest](r)
	if invalid != nil {
		return invalid
	}
	if input.ExpectedGeneration == nil {
		return accessResponseError(r, rbac.ErrInvalid)
	}
	input.Change.ExpectedGeneration = *input.ExpectedGeneration

	generation, err := ops.ChangeAccess(r.Context(), input.Change)
	if err != nil {
		return accessResponseError(r, err)
	}

	return web.JSON(struct {
		Generation uint64 `json:"generation,string"`
	}{Generation: generation})
}

func accessResponseError(r *web.Request, err error) *web.Response {
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		return panelweb.ResponseError(r, http.StatusUnauthorized, "Sign in to continue.")
	case errors.Is(err, rbac.ErrDenied), errors.Is(err, resource.ErrForbidden):
		return panelweb.PanelRejection(r, http.StatusForbidden, "Access denied.")
	case errors.Is(err, rbac.ErrConflict):
		return panelweb.CodedResponseError(
			r, http.StatusConflict, "access_conflict", "Access changed. Reload the latest state before editing.",
		)
	case errors.Is(err, rbac.ErrRoleExists):
		return panelweb.CodedResponseError(r, http.StatusConflict, "access_role_exists", "A role with this ID already exists.")
	case errors.Is(err, rbac.ErrLastManager):
		return panelweb.CodedResponseError(
			r, http.StatusConflict, "access_last_manager", "At least one global access manager must remain.",
		)
	case errors.Is(err, rbac.ErrLastSuperuser):
		return panelweb.CodedResponseError(
			r, http.StatusConflict, "access_last_superuser", "At least one active superuser must remain.",
		)
	case errors.Is(err, rbac.ErrInvalid):
		return panelweb.CodedResponseError(r, http.StatusUnprocessableEntity, "access_invalid", "Check the submitted fields.")
	case errors.Is(err, rbac.ErrReadOnly):
		return panelweb.CodedResponseError(r, http.StatusForbidden, "access_read_only", "The access provider is read-only.")
	case errors.Is(err, rbac.ErrUnavailable), errors.Is(err, panel.ErrPanelNotRegistered):
		return web.Abort(http.StatusServiceUnavailable)
	default:
		return web.Fail(err)
	}
}
