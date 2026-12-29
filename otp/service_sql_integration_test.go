//go:build !flintfast

//nolint:testpackage // The deterministic clock is internal; public operations go through Laravel registration.
package otp

import (
	"crypto/rand"
	"os"
	"strings"
	"testing"
)

func TestConcurrentConsumeAppliesOneHostOperation(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { concurrentHostAction(t, newFixture(t, 6)) })
	for name, variable := range map[string]string{"postgres": "FLINT_TEST_OTP_POSTGRES_URL", "mysql": "FLINT_TEST_OTP_MYSQL_URL"} {
		t.Run(name, func(t *testing.T) {
			dsn := os.Getenv(variable)
			if dsn == "" {
				t.Skip("set " + variable + " to an isolated test database")
			}
			// The fixture uses fresh tables on every run, even on a reused disposable database.
			prefix := "otp_" + strings.ToLower(rand.Text()[:12]) + "_"
			concurrentHostAction(t, databaseFixture(t, 6, dsn, prefix))
		})
	}
}
