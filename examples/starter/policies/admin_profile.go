package policies

import (
	"context"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/examples/starter/database/seeders"
	"github.com/gratiflow/flint-go/examples/starter/models"
	"github.com/gratiflow/flint-go/resource"
)

// AdminProfile reserves reading and assigning stores to the demo host owner.
// It does not allow access to auth columns or grant roles to a profile owner.
func AdminProfile(ctx context.Context, operation resource.Operation, _ *models.AdminProfile) error {
	if operation != resource.List && operation != resource.Update {
		return resource.ErrForbidden
	}
	principal, _ := flint.PrincipalFrom(ctx)
	user, err := principalUser(ctx, principal)
	if err != nil {
		return err
	}
	if !user.Admin || user.Email != seeders.DemoEmail {
		return resource.ErrForbidden
	}
	return nil
}
