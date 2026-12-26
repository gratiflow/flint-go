// Package rbac defines transport-independent panel membership and access decisions.
package rbac

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gratiflow/flint-go/internal/panel"
)

// AccessManage grants global administration of the role and membership catalog.
const (
	AccessManage               = "access.manage"
	AccessAdministratorsView   = "access.administrators.view"
	AccessAdministratorsCreate = "access.administrators.create"
	AccessAdministratorsUpdate = "access.administrators.update"
	AccessAdministratorsDelete = "access.administrators.delete"
	AccessAssignmentsManage    = "access.assignments.manage"
	AccessRolesView            = "access.roles.view"
	AccessRolesManage          = "access.roles.manage"
)

// AllGranularAccessPermissions lists every fine-grained access catalog permission.
var AllGranularAccessPermissions = []string{
	AccessAdministratorsView,
	AccessAdministratorsCreate,
	AccessAdministratorsUpdate,
	AccessAdministratorsDelete,
	AccessAssignmentsManage,
	AccessRolesView,
	AccessRolesManage,
}

// StarterRoles builds non-destructive initial roles from the panel's registered permissions.
// Roles are seeded only into an empty role catalog and never grant access.manage,
// access.roles.manage, access.administrators.delete, or flint.inspector.debug.
func StarterRoles(registered map[string]bool) []Role {
	var adminPerms, editorPerms, viewerPerms []string
	for key := range registered {
		switch {
		case key == AccessManage || key == AccessRolesManage || key == AccessAdministratorsDelete || key == "flint.inspector.debug":
			continue
		case strings.HasPrefix(key, "access."):
			if key == AccessAdministratorsView || key == AccessAdministratorsCreate ||
				key == AccessAdministratorsUpdate || key == AccessAssignmentsManage ||
				key == AccessRolesView || key == "access.preview" {
				adminPerms = append(adminPerms, key)
			}
		case key == "flint.appearance.update" || key == "queues:view" || key == "workflows:view" ||
			key == "audit.view" || key == "health:view" || key == "flint.inspector.view":
			adminPerms = append(adminPerms, key)
		case strings.HasSuffix(key, ".list"):
			adminPerms = append(adminPerms, key)
			editorPerms = append(editorPerms, key)
			viewerPerms = append(viewerPerms, key)
		case strings.HasSuffix(key, ".create") || strings.HasSuffix(key, ".update") || strings.HasSuffix(key, ".export"):
			adminPerms = append(adminPerms, key)
			editorPerms = append(editorPerms, key)
		case strings.HasSuffix(key, ".delete") || strings.HasSuffix(key, ".restore") || strings.HasSuffix(key, ".import"):
			adminPerms = append(adminPerms, key)
		}
	}
	return []Role{
		{ID: "administrator", Name: "Administrator", Permissions: sortedUnique(adminPerms)},
		{ID: "editor", Name: "Editor", Permissions: sortedUnique(editorPerms)},
		{ID: "viewer", Name: "Viewer", Permissions: sortedUnique(viewerPerms)},
	}
}

func sortedUnique(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			out = append(out, k)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Mutations of the role and membership catalog.
const (
	AddMember    = "add_member"
	RemoveMember = "remove_member"
	CreateRole   = "create_role"
	PutRole      = "put_role"
	DeleteRole   = "delete_role"
	AssignRole   = "assign_role"
	RevokeRole   = "revoke_role"
)

// Typed access failures are independent of protocol.
var (
	ErrDenied        = errors.New("flint: access denied")
	ErrRoleExists    = errors.New("flint: role ID already exists")
	ErrConflict      = errors.New("flint: access catalog changed")
	ErrInvalid       = errors.New("flint: invalid access catalog data")
	ErrLastManager   = errors.New("flint: an active global access manager is required")
	ErrLastSuperuser = errors.New("flint: an active superuser is required")
	ErrUnavailable   = errors.New("flint: access decisions unavailable")
	ErrReadOnly      = errors.New("flint: access source is read-only")
)

// ScopeRef identifies one area in a host domain. Its zero value grants access across the panel.
type ScopeRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Global indicates a panel-wide scope.
func (s ScopeRef) Global() bool { return s == ScopeRef{} }

// Valid reports whether the scope is global or has a complete kind and identifier.
func (s ScopeRef) Valid() bool {
	return s.Global() || (validID(s.Kind) && len(s.ID) <= 4096 && utf8.ValidString(s.ID) && strings.TrimSpace(s.ID) != "")
}

// Role groups reusable permission keys.
type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

// Assignment grants a role to an active panel participant in one scope.
type Assignment struct {
	Principal panel.Principal `json:"principal"`
	RoleID    string          `json:"roleId"`
	Scope     ScopeRef        `json:"scope"`
}

// Snapshot describes one complete committed version of the access catalog.
// Generation must increase on each authoritative change within an installation.
type Snapshot struct {
	Generation  uint64            `json:"generation,string"`
	Members     []panel.Principal `json:"members"`
	Superusers  []panel.Principal `json:"superusers,omitempty"`
	Roles       []Role            `json:"roles"`
	Assignments []Assignment      `json:"assignments"`
}

// Source supplies authoritative, transactionally consistent snapshots.
// The returned data is owned by the caller after Load returns.
type Source interface {
	Load(ctx context.Context) (Snapshot, error)
}

// Manager supplies atomic catalog mutations. Apply must check the actor against
// the current catalog, check ExpectedGeneration and preserve a global access
// manager in the same commit. It returns only a durably committed generation.
type Manager interface {
	Source
	Apply(ctx context.Context, actor panel.Principal, change Change) (uint64, error)
}

// Change replaces or removes the named entity at an expected, committed generation.
type Change struct {
	ExpectedGeneration uint64          `json:"expectedGeneration,string"`
	Operation          string          `json:"operation"`
	Principal          panel.Principal `json:"principal"`
	Role               Role            `json:"role"`
	Assignment         Assignment      `json:"assignment"`
	// RemoveDormantPermissions explicitly drops unregistered keys already stored on this role.
	// Panel.ChangeAccess consumes it for PutRole, then passes the complete role to the manager.
	RemoveDormantPermissions []string `json:"removeDormantPermissions,omitempty"`
}

var (
	idPattern         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	roleIDPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	permissionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]*$`)
)

func validID(key string) bool { return len(key) <= 128 && idPattern.MatchString(key) }

func validRoleID(id string) bool { return len(id) <= 128 && roleIDPattern.MatchString(id) }

// ValidPermission reports whether a permission is a valid capability key.
func ValidPermission(key string) bool { return len(key) <= 128 && permissionPattern.MatchString(key) }

// Validate checks the fields consumed by the selected mutation.
func (change Change) Validate() error {
	if len(change.RemoveDormantPermissions) != 0 && change.Operation != PutRole {
		return ErrInvalid
	}
	switch change.Operation {
	case AddMember, RemoveMember:
		if change.Principal.Valid() {
			return nil
		}
	case CreateRole, PutRole:
		return change.validateRole()
	case DeleteRole:
		if validRoleID(change.Role.ID) {
			return nil
		}
	case AssignRole, RevokeRole:
		if validAssignment(change.Assignment) {
			return nil
		}
	}
	return ErrInvalid
}

func (change Change) validateRole() error {
	keys, err := roleKeys(change.Role)
	if err != nil {
		return err
	}
	for _, key := range change.RemoveDormantPermissions {
		if _, duplicate := keys[key]; !ValidPermission(key) || duplicate {
			return fmt.Errorf("%w: duplicate or invalid inactive permission removal", ErrInvalid)
		}
		keys[key] = struct{}{}
	}
	return nil
}

func roleKeys(role Role) (map[string]struct{}, error) {
	if !validRoleID(role.ID) || len(role.Name) > 255 || !utf8.ValidString(role.Name) || strings.ContainsRune(role.Name, 0) ||
		strings.TrimSpace(role.Name) == "" {
		return nil, fmt.Errorf("%w: role", ErrInvalid)
	}
	keys := make(map[string]struct{}, len(role.Permissions))
	for _, key := range role.Permissions {
		if _, duplicate := keys[key]; !ValidPermission(key) || duplicate {
			return nil, fmt.Errorf("%w: role permission", ErrInvalid)
		}
		keys[key] = struct{}{}
	}
	return keys, nil
}

func validAssignment(assignment Assignment) bool {
	return assignment.Principal.Valid() && validRoleID(assignment.RoleID) && assignment.Scope.Valid()
}
