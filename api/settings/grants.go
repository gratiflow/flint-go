package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/accesscheck"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

// Enroll fixes a verified credential's ceiling once. The management actor
// comes from ctx. The credential owner and opaque ID come from the host's
// verifier. Never call Enroll automatically on the first API request.
func (m *Manager) Enroll(ctx context.Context, name string, identity api.Identity) error {
	return db.Transaction(ctx, func(tx context.Context) error {
		key, err := m.authorizeGrant(tx, name, identity)
		if err != nil {
			return err
		}
		limits, err := m.settings(tx, name, true)
		if err != nil {
			return err
		}
		if !snapshot(limits, identity.Restrictions) {
			return resource.ErrForbidden
		}
		// A unique row, including a revoked one, can never be replaced.
		inserted, err := db.Table(m.grantTable).InsertOrIgnore(tx, db.Values{
			"id": key, "limits": db.NewJSON(*limits), "revoked": false,
		})
		if err != nil {
			return err
		}
		if inserted != 1 {
			return resource.ErrForbidden
		}
		return nil
	})
}

// RevokeGrant permanently invalidates this credential for one publication.
// A new issuance needs a different credential ID.
func (m *Manager) RevokeGrant(ctx context.Context, name string, identity api.Identity) error {
	key, err := m.authorizeGrant(ctx, name, identity)
	if err != nil {
		return err
	}
	n, err := db.Table(m.grantTable).WhereEq("id", key).WhereEq("revoked", false).Update(ctx, db.Values{"revoked": true})
	if err != nil {
		return err
	}
	if n != 1 {
		return resource.ErrForbidden
	}
	return nil
}

// Grant implements api.Config.Grant. The API intersects this snapshot with
// the live publication, the verified caller's restrictions and row policies.
func (m *Manager) Grant(ctx context.Context, name string, identity api.Identity) (*api.Restrictions, error) {
	key, err := m.grantKey(name, identity)
	if err != nil {
		return nil, err
	}
	type saved struct{ Limits db.JSON[api.Restrictions] }
	q := db.Table(m.grantTable).WhereEq("id", key).WhereEq("revoked", false)
	record, err := q.First[saved](db.Writer(ctx))
	if db.IsNotFound(err) {
		return nil, resource.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	limits := &record.Limits.V
	if !complete(limits) {
		return nil, resource.ErrForbidden
	}
	return limits, nil
}

func (m *Manager) authorizeGrant(ctx context.Context, name string, identity api.Identity) (string, error) {
	if !accesscheck.AllowsMutation(ctx) {
		return "", resource.ErrForbidden
	}
	// Check both RBAC grants independently of the host's policy callback.
	for _, op := range []resource.Operation{resource.List, resource.Update} {
		if err := m.compiled.Authorize(ctx, op); err != nil {
			return "", err
		}
	}
	return m.grantKey(name, identity)
}

func (m *Manager) grantKey(name string, identity api.Identity) (string, error) {
	if len(m.entries[name].editable) == 0 || !identity.Principal.Valid() || strings.TrimSpace(identity.CredentialID) == "" {
		return "", resource.ErrForbidden
	}
	// Validated publication names and the fixed-length actor key cannot
	// contain NUL. The credential identifier is opaque and comes last.
	actor := panel.PreferenceKey(identity.Principal)
	if identity.ApplicationID != "" {
		// A host can reuse a credential identifier across OAuth clients.
		// Preserve existing keys for identities without delegation.
		app := sha256.Sum256([]byte(identity.ApplicationID))
		scope := "flint.api.grant.app.v1\x00" + name + "\x00" + actor + "\x00" + string(app[:])
		digest := sha256.Sum256([]byte(scope + identity.CredentialID))
		return hex.EncodeToString(digest[:]), nil
	}
	digest := sha256.Sum256([]byte("flint.api.grant.v1\x00" + name + "\x00" + actor + "\x00" + identity.CredentialID))
	return hex.EncodeToString(digest[:]), nil
}

func snapshot(live, bound *api.Restrictions) bool {
	live.RequireGrant = false
	live.Guest = []api.Operation{}
	if bound != nil {
		if bound.Disabled || bound.PageSize < 0 {
			return false
		}
		live.Operations = narrow(live.Operations, bound.Operations)
		live.Filters = narrow(live.Filters, bound.Filters)
		live.Sorts = narrow(live.Sorts, bound.Sorts)
		if bound.PageSize > 0 {
			live.PageSize = min(live.PageSize, bound.PageSize)
		}
		for op, keys := range bound.Fields {
			if len(keys) == 0 {
				live.Operations = slices.DeleteFunc(live.Operations, func(current api.Operation) bool { return current == op })
			} else if op != api.Delete {
				live.Fields[op] = narrow(live.Fields[op], keys)
			}
		}
	}
	live.Operations = slices.DeleteFunc(live.Operations, func(op api.Operation) bool {
		return op != api.Delete && len(live.Fields[op]) == 0
	})
	return complete(live)
}

func narrow[T comparable](current, allowed []T) []T {
	if allowed == nil {
		return current
	}
	return slices.DeleteFunc(current, func(key T) bool { return !slices.Contains(allowed, key) })
}

func complete(grant *api.Restrictions) bool {
	if grant.Disabled || len(grant.Operations) == 0 {
		return false
	}
	for _, op := range grant.Operations {
		switch op {
		case api.List:
			if grant.PageSize <= 0 || grant.Filters == nil || grant.Sorts == nil {
				return false
			}
		case api.Detail, api.Create, api.Update:
		case api.Delete:
			continue
		default:
			return false
		}
		if len(grant.Fields[op]) == 0 {
			return false
		}
	}
	return true
}
