package keystore

import (
	"context"
	"encoding/hex"
	"regexp"
	"time"

	"github.com/assurrussa/api"
	"go.laravel.com/db"
	"go.laravel.com/schema"
)

var (
	_             api.Store            = (*Store)(nil)
	_             api.NonExpiringStore = (*Store)(nil)
	_             api.TimedStore       = (*Store)(nil)
	_             api.OperationStore   = (*Store)(nil)
	prefixPattern                      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,38}$`)
)

const (
	payload     = "payload"
	clientID    = "client_id"
	grantColumn = "credential_id"
	versionID   = "version_id"
	state       = "state"
)

// Config selects the host installation and authority clock. Now must be safe
// for concurrent calls and defaults to time.Now. Prefix defaults to "flint_".
type Config struct {
	Prefix string
	Now    func() time.Time
}

// Store uses the primary connection of the Laravel Go context passed to each
// call, including a named connection or a surrounding host transaction.
// Custom SQLite drivers must use BEGIN IMMEDIATE like Laravel's SQLite
// driver so a concurrent writer cannot invalidate a transaction's snapshot.
type Store struct {
	clock       func() time.Time
	prefix      string
	clients     string
	credentials string
	versions    string
	operations  string
	guard       string
}

// New validates configuration. Register Migration with the host before use.
func New(cfg Config) (*Store, error) {
	if cfg.Prefix == "" {
		cfg.Prefix = "flint_"
	}
	if !prefixPattern.MatchString(cfg.Prefix) {
		return nil, api.ErrInvalid
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Store{
		clock: cfg.Now, prefix: cfg.Prefix,
		clients: cfg.Prefix + "service_clients", credentials: cfg.Prefix + "service_credentials",
		versions: cfg.Prefix + "service_versions", operations: cfg.Prefix + "service_operations",
		guard: cfg.Prefix + "service_guard",
	}, nil
}

// Migration creates tables for this installation. It can resume after a
// partially committed migration on databases where DDL commits implicitly.
func (s *Store) Migration() db.Migration {
	return db.Migration{Name: "2026_12_27_010000_create_" + s.clients, Run: s.migrate}
}

func (s *Store) migrate(ctx context.Context) error {
	tables := []struct {
		name   string
		create func(t *schema.Blueprint)
	}{
		{s.guard, func(t *schema.Blueprint) {
			t.Integer("id").Primary()
			t.BigInteger("revision")
		}},
		{s.clients, baseTable},
		{s.credentials, func(t *schema.Blueprint) {
			baseTable(t)
			t.String(clientID).Length(256)
		}},
		{s.versions, func(t *schema.Blueprint) {
			baseTable(t)
			t.String(grantColumn).Length(256)
		}},
		{s.operations, func(t *schema.Blueprint) {
			baseTable(t)
			t.String(versionID).Length(256)
			t.String(grantColumn).Length(256)
			t.String(state).Length(16)
		}},
	}
	for _, table := range tables {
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

// MySQL may commit the table and each ALTER separately. Resume at the
// missing index, even if all five tables already exist.
func (s *Store) ensureIndexes(ctx context.Context) error {
	for _, idx := range []struct {
		table, name string
		columns     []string
		unique      bool
	}{
		{s.credentials, "svc_creds_idx", []string{clientID, "id"}, false},
		{s.operations, "svc_version_uq", []string{versionID}, true},
		{s.operations, "svc_pending_idx", []string{state, versionID}, false},
		{s.operations, "svc_by_cred_idx", []string{grantColumn, state}, false},
	} {
		name := s.prefix + idx.name
		check := schema.HasIndex
		if idx.unique {
			check = schema.HasUnique
		}
		exists, err := check(ctx, idx.table, name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := schema.Alter(ctx, idx.table, func(t *schema.Blueprint) {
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

func baseTable(t *schema.Blueprint) {
	t.String("id").Length(256).Primary()
	t.LongText(payload)
}

// Hex preserves case-sensitive identity and ordering even on installations
// using a case-insensitive collation. Operation IDs may contain punctuation.
func key(id string) string { return hex.EncodeToString([]byte(id)) }

func validID(id string) bool { return id != "" && len(id) <= 128 }

// Now returns the current authority time in UTC.
func (s *Store) Now() time.Time { return s.clock().UTC() }

// SupportsNonExpiring permits explicit api.WithNonExpiring issuance.
func (*Store) SupportsNonExpiring() bool { return true }

// Serialize infrequent administrative mutations per installation, including
// receipt checks across clients. Write first so SQLite never needs to upgrade
// a read snapshot to a writer. Authentication doesn't acquire this lock.
func (s *Store) write(ctx context.Context, fn func(tx context.Context) error) error {
	err := db.TransactionWithAttempts(db.Writer(ctx), 3, func(tx context.Context) error {
		n, err := db.Table(s.guard).WhereEq("id", 1).Increment(tx, "revision", 1)
		if err != nil {
			return err
		}
		if n != 1 {
			return api.ErrUnavailable
		}
		return fn(tx)
	})
	if db.IsUniqueViolation(err) {
		return api.ErrConflict
	}
	return err
}

func byID(table, id string) *db.Query { return db.Table(table).WhereEq("id", key(id)) }

func read[T any](ctx context.Context, query *db.Query) (T, error) {
	if db.InTransaction(ctx) {
		// See the latest committed state even if a surrounding MySQL transaction
		// established an earlier REPEATABLE READ snapshot.
		query = query.LockForUpdate()
	}
	item, err := query.Select(payload).First[db.JSON[T]](db.Writer(ctx))
	if db.IsNotFound(err) {
		return item.V, api.ErrNotFound
	}
	return item.V, err
}

// A primary connection can still see an old snapshot in a host transaction.
// A locking read sees current rows on MySQL and MariaDB. PostgreSQL rejects
// concurrent changes under REPEATABLE READ, failing verification closed.
// SQLite uses BEGIN IMMEDIATE, so the driver omits the row-lock clause.
func currentRead(ctx context.Context, q *db.Query) *db.Query {
	if db.InTransaction(ctx) {
		return q.SharedLock()
	}
	return q
}

func page[T any](ctx context.Context, query *db.Query, column, after string, limit int) ([]T, error) {
	if limit < 1 || limit > 1000 || len(after) > 128 {
		return nil, api.ErrInvalid
	}
	query = currentRead(ctx, query)
	rows, err := query.Select(payload).WhereGt(column, key(after)).OrderBy(column).Limit(limit).Get[db.JSON[T]](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	items := make([]T, len(rows))
	for i, row := range rows {
		items[i] = row.V
	}
	return items, nil
}

func update[T any](ctx context.Context, table, id string, value T) error {
	_, err := byID(table, id).Update(ctx, db.Values{payload: db.NewJSON(value)})
	return err
}
