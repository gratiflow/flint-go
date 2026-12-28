//nolint:testpackage // The worker lease and payload cleanup are verified at their storage boundary.
package adminauth

import (
	"strings"
	"testing"

	"go.laravel.com/db"
)

func TestConcurrentTOTPConsumeAndAtomicOwnerRecovery(t *testing.T) {
	forEachSecurityDB(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		s := Settings{MFA: Required, RecoveryEmail: securityTestEmail, RecoveryToken: strings.Repeat("9a", 32)}
		_, ctx, account := setupSecurityDB(t, s, dsn, driver)
		checkFactorRaces(t, ctx, s, account)
	})
}

func TestConcurrentEmailConfirmationProtectsUniqueAddress(t *testing.T) {
	forEachSecurityDB(t, checkConcurrentEmailConfirmation)
}
