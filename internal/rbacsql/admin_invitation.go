package rbacsql

import (
	"context"
	"errors"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/rbac"
)

// LockInvitationOwner checks that actorID is either an active owner or an active
// administrator holding global access.manage or access.administrators.create,
// and serializes the invitation operation with access catalog writes.
func LockInvitationOwner(ctx context.Context, actorID int64) error {
	return lockAdminCapability(ctx, actorID, false, rbac.AccessAdministratorsCreate)
}

// LockGeneration takes the catalogue writer lock before an account lock.
func LockGeneration(ctx context.Context) error {
	if !db.InTransaction(ctx) {
		return rbac.ErrDenied
	}
	table := panelstore.Table(ctx, generationTable)
	_, err := db.Exec(db.Writer(ctx), "UPDATE "+table+" SET generation = generation WHERE singleton_id = 1")
	return err
}

func lockAdminCapability(ctx context.Context, actorID int64, lockOwnershipChanges bool, requiredPermission string) error {
	if actorID <= 0 {
		return rbac.ErrDenied
	}
	if err := LockGeneration(ctx); err != nil {
		return err
	}
	if lockOwnershipChanges {
		if _, err := lockAdminSetup(ctx); err != nil {
			return err
		}
	}
	owners := panelstore.Table(ctx, adminOwnerTable)
	accounts := panelstore.Table(ctx, panelstore.AdminAccounts)
	isOwner, err := db.SelectOne[bool](db.Writer(ctx),
		"SELECT EXISTS (SELECT 1 FROM "+owners+" o JOIN "+accounts+
			" a ON a.id = o.account_id WHERE o.account_id = ? AND a.deleted_at IS NULL)", actorID)
	if err != nil {
		return err
	}
	if isOwner {
		return nil
	}
	// Check active non-owner account with global access.manage or requiredPermission.
	activeAccount, err := adminAccounts(ctx).WhereEq("id", actorID).WhereNull("deleted_at").Exists(ctx)
	if err != nil {
		return err
	}
	if !activeAccount {
		return rbac.ErrDenied
	}
	key := principalKey(adminPrincipal(actorID))
	assignments := panelstore.Table(ctx, assignmentsTable)
	members := panelstore.Table(ctx, membersTable)
	roles := panelstore.Table(ctx, rolesTable)
	perms := panelstore.Table(ctx, permissionsTable)
	allowed, err := db.SelectOne[bool](db.Writer(ctx),
		"SELECT EXISTS (SELECT 1 FROM "+assignments+" a JOIN "+members+" m ON m.member_key = a.member_key "+
			"JOIN "+roles+" r ON r.role_id = a.role_id JOIN "+perms+" p ON p.role_id = r.role_id "+
			"WHERE m.member_key = ? AND a.scope_kind = '' AND a.scope_id = '' AND (p.permission_key = ? OR p.permission_key = ?))",
		key, rbac.AccessManage, requiredPermission)
	if err != nil {
		return err
	}
	if !allowed {
		return rbac.ErrDenied
	}
	return nil
}

func AdminEmailExists(ctx context.Context, email string) (bool, error) {
	return adminAccounts(ctx).WhereEq("email", email).Exists(ctx)
}

func AdminEmailInUse(err error) bool { return errors.Is(err, errAdminEmailInUse) }

// InsertInvitedAdmin must follow LockInvitationOwner in the same transaction.
// It admits one ordinary principal without a role assignment or ownership.
func InsertInvitedAdmin(
	ctx context.Context, email, passwordHash string, audit func(context.Context, int64) error,
) (uint64, error) {
	if !db.InTransaction(ctx) {
		return 0, rbac.ErrInvalid
	}
	id, err := insertAdmin(ctx, email, passwordHash, audit)
	if err != nil {
		return 0, err
	}
	identity := adminPrincipal(id)
	member := db.Table(panelstore.Table(ctx, membersTable)).On(db.From(ctx).Writer())
	err = member.Insert(ctx, db.Values{
		"member_key": principalKey(identity), "member_namespace": identity.Namespace, "member_subject": encodeText(identity.Subject),
	})
	if err != nil {
		return 0, err
	}
	table := panelstore.Table(ctx, generationTable)
	catalog := db.Table(table).On(db.From(ctx).Writer()).WhereEq("singleton_id", 1)
	if _, err := db.Exec(db.Writer(ctx), "UPDATE "+table+" SET generation = generation + 1 WHERE singleton_id = 1"); err != nil {
		return 0, err
	}
	row, err := catalog.First[struct{ Generation uint64 }](ctx)
	return row.Generation, err
}

// InsertInvitedSSOAdmin atomically creates an ordinary SSO-only member account
// (empty password hash) without ownership, invoking onCreate inside the same
// transaction to bind the verified SSO link and audit record.
func InsertInvitedSSOAdmin(
	ctx context.Context, email string, onCreate func(context.Context, int64) error,
) (uint64, error) {
	return InsertInvitedAdmin(ctx, email, "", onCreate)
}
