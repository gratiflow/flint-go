package e2etest_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"

	"github.com/gratiflow/flint-go/mcp"
)

func TestRemoteMCPGrant(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, env string
		driver    db.Driver
	}{
		{"sqlite", "", nil},
		{"postgres", "FLINT_TEST_MCP_REMOTE_POSTGRES_URL", postgres.Driver},
		{"mysql", "FLINT_TEST_MCP_REMOTE_MYSQL_URL", mysql.Driver},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("provide isolated fixture " + tc.env)
			}
			f, _ := setupMCPTransports(t, dsn, tc.driver, remoteConfig())
			f.post(t, f.cookie, remotePath, remoteBody).AssertStatus(http.StatusForbidden)
			f.permissions(t, mcp.Use, mcp.Remote, "reports.related")
			f.post(t, f.cookie, remotePath, strings.Replace(remoteBody, "stock", "analytics", 1)).AssertStatus(http.StatusForbidden)
			f.post(t, f.cookie, remotePath, strings.Replace(f.remoteForm(t), mcpPassword, "wrong", 1)).
				AssertStatus(http.StatusUnprocessableEntity)
			checkRemoteGrant(t, f)
		})
	}
}
