package e2etest_test

import (
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func TestRemoteMCPProposals(t *testing.T) {
	t.Parallel()
	runRemoteProposalDBs(t, "FLINT_TEST_MCP_REMOTE_PROPOSALS", proposalRemoteConfig(), func(t *testing.T, f *mcpProposalFixture) {
		t.Helper()
		if exists, err := schema.HasTable(f.app.Context(), "guard_mcp_keys"); err != nil || exists {
			t.Fatal("HTTP-only installed personal keys", err)
		}
		_, token := f.proposalToken(t, "stock", grantsBoth)
		f.reader = f.connectRemote(t, token, true, true)
		id := f.checkRemoteCreation(t, token)
		f.checkValidationWithdrawal(t, id)
		f.checkUpdate(t, id)
		f.checkConflicts(t, id)
		if db.From(f.app.Context()).Dialect() != db.SQLite {
			f.checkLockDeadline(t, id)
		}
		f.checkRemoteReissue(t, id)
	})
}

func TestRemoteMCPMixedBudget(t *testing.T) {
	t.Parallel()
	cfg := proposalRemoteConfig()
	cfg.Stdio = true
	runRemoteProposalDBs(t, "FLINT_TEST_MCP_MIXED_PROPOSALS", cfg, checkMixedBudget)
}

func TestRemoteMCPReadOnlyStdio(t *testing.T) {
	t.Parallel()
	cfg := proposalRemoteConfig()
	cfg.Stdio, cfg.StdioReadOnly = true, []string{exportKey}
	runRemoteProposalDBs(t, "FLINT_TEST_MCP_READ_ONLY_STDIO", cfg, checkReadOnlyStdio)
}
