package rbacsql

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbac"
)

// ChangeAdminTrash changes admission, not identity or role assignments. Owner
// changes and account transitions share the same catalog lock; owner removal
// must be a separate, explicit operator action before discarding an account.
// An active Owner or an active administrator holding global access.manage or
// access.administrators.delete (for trash) / access.administrators.update (for restore)
// may perform this transition on non-owners with equal or narrower permissions.
func ChangeAdminTrash(ctx context.Context, actorID, targetID, expectedVersion int64, restore bool) error {
	if db.InTransaction(ctx) || targetID <= 0 || expectedVersion < 0 {
		return rbac.ErrInvalid
	}
	if actorID == targetID {
		return rbac.ErrDenied
	}
	return db.Transaction(ctx, func(tx context.Context) error {
		required := rbac.AccessAdministratorsDelete
		if restore {
			required = rbac.AccessAdministratorsUpdate
		}
		if err := lockAdminCapability(tx, actorID, true, required); err != nil {
			return err
		}
		owner, err := db.Table(panelstore.Table(tx, adminOwnerTable)).On(db.From(tx).Writer()).
			WhereEq("account_id", targetID).Exists(tx)
		if err != nil {
			return err
		}
		if owner {
			return rbac.ErrDenied
		}
		if err := ensureActorDominatesTarget(tx, actorID, targetID); err != nil {
			return err
		}
		q := adminAccounts(tx).WhereEq("id", targetID).WhereEq("security_version", expectedVersion)
		var deletedAt any
		if restore {
			q = q.WhereNotNull("deleted_at")
		} else {
			q = q.WhereNull("deleted_at")
			deletedAt = time.Now().UTC()
		}
		n, err := q.Update(tx, db.Values{"deleted_at": deletedAt, "security_version": db.Raw("security_version + 1")})
		if err != nil {
			return err
		}
		if n != 1 {
			return rbac.ErrConflict
		}
		return nil
	})
}

// UpdateAdminDisplayName edits the display name of a non-owner administrator
// under the catalog lock when actorID is an active owner or holds global
// access.manage or access.administrators.update with equal or broader grants.
func UpdateAdminDisplayName(ctx context.Context, actorID, targetID int64, displayName string) error {
	trimmed := strings.TrimSpace(displayName)
	if db.InTransaction(ctx) || targetID <= 0 || trimmed == "" || !utf8.ValidString(trimmed) ||
		utf8.RuneCountInString(trimmed) > 120 || strings.IndexFunc(trimmed, unicode.IsControl) != -1 {
		return rbac.ErrInvalid
	}
	if actorID == targetID {
		return rbac.ErrDenied
	}
	return db.Transaction(ctx, func(tx context.Context) error {
		if err := lockAdminCapability(tx, actorID, false, rbac.AccessAdministratorsUpdate); err != nil {
			return err
		}
		if err := authorizeDisplayNameTarget(tx, actorID, targetID); err != nil {
			return err
		}
		n, err := adminAccounts(tx).WhereEq("id", targetID).WhereNull("deleted_at").
			Update(tx, db.Values{"display_name": trimmed})
		if err != nil {
			return err
		}
		if n != 1 {
			return rbac.ErrConflict
		}
		return nil
	})
}

func authorizeDisplayNameTarget(tx context.Context, actorID, targetID int64) error {
	targetOwner, err := db.Table(panelstore.Table(tx, adminOwnerTable)).On(db.From(tx).Writer()).
		WhereEq("account_id", targetID).Exists(tx)
	if err != nil {
		return err
	}
	actorOwner, err := db.Table(panelstore.Table(tx, adminOwnerTable)).On(db.From(tx).Writer()).
		WhereEq("account_id", actorID).Exists(tx)
	if err != nil {
		return err
	}
	if targetOwner {
		return rbac.ErrDenied
	}
	if actorOwner {
		return nil
	}
	return ensureActorDominatesTarget(tx, actorID, targetID)
}

func ensureActorDominatesTarget(ctx context.Context, actorID, targetID int64) error {
	owners := panelstore.Table(ctx, adminOwnerTable)
	accounts := panelstore.Table(ctx, panelstore.AdminAccounts)
	isOwner, err := db.SelectOne[bool](db.Writer(ctx),
		"SELECT EXISTS (SELECT 1 FROM "+owners+" o JOIN "+accounts+
			" a ON a.id = o.account_id WHERE o.account_id = ? AND a.deleted_at IS NULL)", actorID)
	if err != nil || isOwner {
		return err
	}
	actorKey := principalKey(adminPrincipal(actorID))
	targetKey := principalKey(adminPrincipal(targetID))
	assignments := panelstore.Table(ctx, assignmentsTable)
	members := panelstore.Table(ctx, membersTable)
	roles := panelstore.Table(ctx, rolesTable)
	perms := panelstore.Table(ctx, permissionsTable)
	isManager, err := db.SelectOne[bool](db.Writer(ctx),
		"SELECT EXISTS (SELECT 1 FROM "+assignments+" a JOIN "+members+" m ON m.member_key = a.member_key "+
			"JOIN "+roles+" r ON r.role_id = a.role_id JOIN "+perms+" p ON p.role_id = r.role_id "+
			"WHERE m.member_key = ? AND a.scope_kind = '' AND a.scope_id = '' AND p.permission_key = ?)",
		actorKey, rbac.AccessManage)
	if err != nil || isManager {
		return err
	}
	// Verify every permission held by target (in any scope) is held globally by actor.
	broader, err := db.SelectOne[bool](db.Writer(ctx),
		"SELECT EXISTS (SELECT 1 FROM "+assignments+" ta JOIN "+members+" tm ON tm.member_key = ta.member_key "+
			"JOIN "+roles+" tr ON tr.role_id = ta.role_id JOIN "+perms+" tp ON tp.role_id = tr.role_id "+
			"WHERE tm.member_key = ? AND NOT EXISTS ("+
			"SELECT 1 FROM "+assignments+" aa JOIN "+members+" am ON am.member_key = aa.member_key "+
			"JOIN "+roles+" ar ON ar.role_id = aa.role_id JOIN "+perms+" ap ON ap.role_id = ar.role_id "+
			"WHERE am.member_key = ? AND aa.scope_kind = '' AND aa.scope_id = '' AND ap.permission_key = tp.permission_key))",
		targetKey, actorKey)
	if err != nil {
		return err
	}
	if broader {
		return rbac.ErrDenied
	}
	return nil
}
