//nolint:testpackage // Covers the registered renderer and effective template filesystem.
package adminauth

import (
	"testing"

	"go.laravel.com/db"
)

func TestNativeAuthMailLifecycle(t *testing.T) {
	forEachSecurityDB(t, func(t *testing.T, dsn string, driver db.Driver) {
		t.Helper()
		for _, language := range []string{"en", "ru"} {
			t.Run(language, func(t *testing.T) { checkNativeAuthMailLifecycle(t, dsn, driver, language) })
		}
	})
}
