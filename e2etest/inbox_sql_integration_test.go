package e2etest_test

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxStorage(t *testing.T) {
	t.Parallel()
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			t.Parallel()
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "inbox.sqlite")
			if driver != "sqlite" {
				key := "FLINT_TEST_INBOX_" + strings.ToUpper(driver) + "_URL"
				dsn = os.Getenv(key)
				if dsn == "" {
					t.Skip(key + " requires an isolated database")
				}
			}
			f := testInbox(t, dsn, rand.Text())
			f.client.Command("migrate --force").AssertSuccessful()
			f.testDelivery(t)
			f.testIsolation(t)
			f.testReadBoundary(t)
			f.testConcurrentReads(t)
		})
	}
}
