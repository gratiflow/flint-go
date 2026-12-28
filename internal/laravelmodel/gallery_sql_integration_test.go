//go:build !flintfast

package laravelmodel_test

import (
	"testing"

	"go.laravel.com/db"
)

func TestGalleryReorderCoverConflictAndUniqueConstraint(t *testing.T) {
	t.Run("app", func(t *testing.T) { testGallerySave(t, nil) })
	t.Run("business", func(t *testing.T) {
		resourceDatabases(t, func(t *testing.T, dsn string, driver db.Driver) {
			t.Helper()
			conn, err := db.Open(db.Config{URL: dsn}, driver)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			testGallerySave(t, conn)
		})
	})
}
