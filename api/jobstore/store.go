// Package jobstore stores resource API jobs on the host's Laravel Go writer.
package jobstore

import (
	"context"
	"encoding/json/v2"
	"errors"
	"reflect"
	"regexp"
	"time"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/resource"
)

var (
	_            api.JobStore = (*Store)(nil)
	tablePattern              = regexp.MustCompile(`^[a-z][a-z0-9_]{0,50}$`)
	idPattern                 = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errLostLease              = errors.New("jobstore: attempt no longer owns the lease")
)

const (
	status  = "status"
	attempt = "attempt"
	readyAt = "ready_at"
	payload = "payload"
)

// Store persists jobs for one installation. Use New and register Migration.
type Store struct {
	table  string
	cursor string
}

// New selects an explicit table. Leave room for the index suffix within
// PostgreSQL's 63-byte identifier limit.
func New(table string) (*Store, error) {
	if !tablePattern.MatchString(table) {
		return nil, errors.New("jobstore: invalid table name")
	}
	return &Store{table: table, cursor: table + "_pending"}, nil
}

// Migration creates the job table and dispatch cursor. Repeating it preserves
// both jobs and the current position after partially committed MySQL DDL.
func (s *Store) Migration() db.Migration {
	return db.Migration{Name: "2026_12_27_030100_create_" + s.table, Run: s.migrate}
}

func (s *Store) migrate(ctx context.Context) error {
	if exists, err := schema.HasTable(ctx, s.table); err != nil {
		return err
	} else if !exists {
		if err := schema.Create(ctx, s.table, func(t *schema.Blueprint) {
			t.String("id").Length(32).Primary()
			t.String(status).Length(16)
			t.BigInteger(attempt)
			t.BigInteger(readyAt)
			t.LongText(payload)
		}); err != nil {
			return err
		}
	}
	name := s.table + "_pending_idx"
	if exists, err := schema.HasIndex(ctx, s.table, name); err != nil {
		return err
	} else if !exists {
		if err := schema.Alter(ctx, s.table, func(t *schema.Blueprint) {
			t.Index(status, readyAt, "id").Name(name)
		}); err != nil {
			return err
		}
	}
	return s.migrateCursor(ctx)
}

// Bind the encrypted command and result to the installation, row and all
// scheduling metadata. ReadyAt records insertion, retry eligibility or
// lease expiry, depending on the job status and attempt.
type entry struct {
	Table   string  `json:"table"`
	Job     api.Job `json:"job"`
	ReadyAt int64   `json:"readyAt"`
}

type row struct {
	Status  string `db:"status"`
	Attempt int64  `db:"attempt"`
	ReadyAt int64  `db:"ready_at"`
	Payload string `db:"payload"`
}

func (e entry) values(ctx context.Context) (db.Values, error) {
	// Preserve nil fields and results across claims and restarts.
	raw, err := json.Marshal(e, json.FormatNilSliceAsNull(true))
	if err != nil {
		return nil, errors.New("jobstore: invalid job data")
	}
	data, err := crypt.EncryptString(ctx, string(raw))
	if err != nil {
		return nil, err
	}
	return db.Values{status: e.Job.Status, attempt: e.Job.Attempt, readyAt: e.ReadyAt, payload: data}, nil
}

// Add inserts a fresh job. Duplicate IDs cannot replace an existing job.
func (s *Store) Add(ctx context.Context, job api.Job) error {
	if !idPattern.MatchString(job.ID) || job.Status != api.JobQueued || job.Attempt != 0 || job.Result != nil {
		return errors.New("jobstore: invalid new job")
	}
	values, err := (entry{Table: s.table, Job: job, ReadyAt: date.Now(ctx).UnixNano()}).values(ctx)
	if err != nil {
		return err
	}
	values["id"] = job.ID
	return db.Table(s.table).Insert(db.Writer(ctx), values)
}

func (s *Store) read(ctx context.Context, q *db.Query, id string) (entry, error) {
	if !idPattern.MatchString(id) {
		return entry{}, resource.ErrNotFound
	}
	if db.InTransaction(ctx) {
		// Read the current version even inside a MySQL repeatable-read snapshot.
		// Laravel's SQLite driver uses BEGIN IMMEDIATE instead of row locks.
		q = q.LockForUpdate()
	}
	r, err := q.WhereEq("id", id).First[row](db.Writer(ctx))
	if db.IsNotFound(err) {
		return entry{}, resource.ErrNotFound
	}
	if err != nil {
		return entry{}, err
	}
	var e entry
	raw, err := crypt.DecryptString(ctx, r.Payload)
	if err != nil || json.Unmarshal([]byte(raw), &e) != nil || e.Table != s.table || e.Job.ID != id || e.Job.Status != r.Status ||
		e.Job.Attempt != r.Attempt || e.ReadyAt != r.ReadyAt {
		return entry{}, errors.New("jobstore: invalid encrypted job")
	}
	return e, nil
}

// Get reads the job from the writer, including any surrounding host transaction.
func (s *Store) Get(ctx context.Context, id string) (api.Job, error) {
	e, err := s.read(ctx, db.Table(s.table), id)
	return e.Job, err
}

func (s *Store) ready(ctx context.Context) *db.Query {
	// A fresh job can run immediately even when the producer's clock is ahead.
	return db.Table(s.table).WhereGroup(func(q *db.Query) *db.Query {
		return q.WhereEq(status, api.JobQueued).WhereEq(attempt, 0).OrWhereGroup(func(due *db.Query) *db.Query {
			return due.WhereIn(status, []string{api.JobQueued, api.JobRunning}).WhereLe(readyAt, date.Now(ctx).UnixNano())
		})
	})
}

// Claim reserves a queued or abandoned job. Concurrent deliveries see at most
// one successful claim per attempt.
func (s *Store) Claim(ctx context.Context, id string, lease time.Duration) (api.Job, bool, error) {
	if lease <= 0 {
		return api.Job{}, false, errors.New("jobstore: expected a positive lease")
	}
	job, err := db.TransactionValueWithAttempts(db.Writer(ctx), 3, func(tx context.Context) (api.Job, error) {
		old, err := s.read(tx, s.ready(tx), id)
		if errors.Is(err, resource.ErrNotFound) {
			return api.Job{}, nil
		}
		if err != nil {
			return api.Job{}, err
		}
		next := old
		next.Job.Status = api.JobRunning
		next.Job.Attempt++
		now := date.Now(tx)
		next.ReadyAt = now.Add(lease).UnixNano()
		if next.ReadyAt <= now.UnixNano() {
			return api.Job{}, errors.New("jobstore: lease deadline out of range")
		}
		return next.Job, s.replace(tx, old, next)
	})
	return job, job.ID != "", err
}

// Finish writes only the terminal status and result of the current live attempt.
func (s *Store) Finish(ctx context.Context, job api.Job) error {
	switch job.Status {
	case api.JobSucceeded, api.JobFailed, api.JobDenied:
	default:
		return errors.New("jobstore: expected a terminal status")
	}
	return s.release(ctx, job, 0)
}

// Defer returns the unchanged live attempt to the queue. Only a subsequent
// claim at or after the retry time increments the attempt.
func (s *Store) Defer(ctx context.Context, job api.Job, delay time.Duration) error {
	if job.Status != api.JobRunning || delay < 0 {
		return errors.New("jobstore: expected a running job and non-negative delay")
	}
	return s.release(ctx, job, delay)
}

func (s *Store) release(ctx context.Context, job api.Job, delay time.Duration) error {
	return db.TransactionWithAttempts(db.Writer(ctx), 3, func(tx context.Context) error {
		q := db.Table(s.table).WhereEq(status, api.JobRunning).WhereEq(attempt, job.Attempt)
		old, err := s.read(tx, q, job.ID)
		if errors.Is(err, resource.ErrNotFound) {
			return errLostLease
		}
		if err != nil {
			return err
		}
		next := old
		if job.Status != api.JobRunning {
			next.ReadyAt = 0
			next.Job.Status, next.Job.Result = job.Status, job.Result
		}
		if !reflect.DeepEqual(next.Job, job) {
			return errors.New("jobstore: job definition changed")
		}
		if job.Status == api.JobRunning {
			now := date.Now(tx)
			next.ReadyAt = now.Add(delay).UnixNano()
			if next.ReadyAt < now.UnixNano() {
				return errors.New("jobstore: retry time out of range")
			}
			next.Job.Status = api.JobQueued
		}
		return s.replace(tx, old, next)
	})
}

func (s *Store) replace(ctx context.Context, old, next entry) error {
	values, err := next.values(ctx)
	if err != nil {
		return err
	}
	q := db.Table(s.table).WhereEq("id", old.Job.ID).WhereEq(status, old.Job.Status).
		WhereEq(attempt, old.Job.Attempt).WhereEq(readyAt, old.ReadyAt)
	if next.Job.Status != api.JobRunning {
		// Check after locking the row and encrypting the result, even when
		// another worker has not yet reclaimed an expired lease.
		q = q.WhereGt(readyAt, date.Now(ctx).UnixNano())
	}
	n, err := q.Update(ctx, values)
	if err != nil {
		return err
	}
	if n != 1 {
		return errLostLease
	}
	return nil
}
