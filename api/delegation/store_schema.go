package delegation

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

const (
	requestColumn = "request_digest"
	codeColumn    = "code_digest"
	tokenColumn   = "token_digest"
	ownerColumn   = "owner_key"
	clientColumn  = "client_key"
	stageColumn   = "stage"
	pruneColumn   = "prune_at"
	payloadColumn = "payload"
)

// Migration installs the authorization ledger and its serialization row.
// Rerunning it repairs partial DDL on databases with implicit commits.
func (s *Store) Migration() db.Migration {
	return db.Migration{Name: "2026_12_27_020000_create_" + s.table, Run: s.migrate}
}

func (s *Store) migrate(ctx context.Context) error {
	for _, table := range []struct {
		name   string
		create func(*schema.Blueprint)
	}{
		{s.guard, func(t *schema.Blueprint) {
			t.Integer("id").Primary()
			t.BigInteger("revision")
		}},
		{s.table, func(t *schema.Blueprint) {
			t.String(requestColumn).Length(64).Primary()
			t.String(codeColumn).Length(64).Nullable()
			t.String(tokenColumn).Length(64).Nullable()
			t.String(ownerColumn).Length(64)
			t.String(clientColumn).Length(64)
			t.String(stageColumn).Length(16)
			t.String(pruneColumn).Length(24)
			t.LongText(payloadColumn)
		}},
	} {
		exists, err := schema.HasTable(ctx, table.name)
		if err != nil {
			return err
		}
		if !exists {
			if err := schema.Create(ctx, table.name, table.create); err != nil {
				return err
			}
		}
	}
	if err := s.ensureIndexes(ctx); err != nil {
		return err
	}
	_, err := db.Table(s.guard).InsertOrIgnore(ctx, db.Values{"id": 1, "revision": 0})
	return err
}

func (s *Store) ensureIndexes(ctx context.Context) error {
	for _, idx := range []struct {
		name    string
		columns []string
		unique  bool
	}{
		{"oauth_code_uq", []string{codeColumn}, true},
		{"oauth_token_uq", []string{tokenColumn}, true},
		{"oauth_owner_idx", []string{ownerColumn, clientColumn}, false},
		{"oauth_prune_idx", []string{pruneColumn, requestColumn}, false},
	} {
		name := s.prefix + idx.name
		check := schema.HasIndex
		if idx.unique {
			check = schema.HasUnique
		}
		if exists, err := check(ctx, s.table, name); err != nil {
			return err
		} else if exists {
			continue
		}
		if err := schema.Alter(ctx, s.table, func(t *schema.Blueprint) {
			if idx.unique {
				t.Unique(idx.columns...).Name(name)
			} else {
				t.Index(idx.columns...).Name(name)
			}
		}); err != nil {
			return err
		}
	}
	return nil
}
