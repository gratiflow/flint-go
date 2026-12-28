package jobstore

import (
	"context"
	"errors"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

const (
	lastID = "last_id"
	lastAt = "last_at"
	endID  = "end_id"
	endAt  = "end_at"
)

func (s *Store) migrateCursor(ctx context.Context) error {
	if exists, err := schema.HasTable(ctx, s.cursor); err != nil {
		return err
	} else if !exists {
		if err := schema.Create(ctx, s.cursor, func(t *schema.Blueprint) {
			t.Integer("id").Primary()
			t.String(lastID).Length(32)
			t.BigInteger(lastAt)
			t.String(endID).Length(32)
			t.BigInteger(endAt)
		}); err != nil {
			return err
		}
	}
	_, err := db.Table(s.cursor).InsertOrIgnore(ctx, db.Values{"id": 1, lastID: "", lastAt: 0, endID: "", endAt: 0})
	return err
}

type position struct {
	ID      string `db:"id"`
	ReadyAt int64  `db:"ready_at"`
}

type cursor struct {
	LastID string `db:"last_id"`
	LastAt int64  `db:"last_at"`
	EndID  string `db:"end_id"`
	EndAt  int64  `db:"end_at"`
}

// Pending advances a shared dispatch cursor in readiness order, breaking ties
// by ID. It never opens a payload or changes a job's eligibility for Claim.
func (s *Store) Pending(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 {
		return nil, errors.New("jobstore: expected a positive limit")
	}
	return db.TransactionValueWithAttempts(db.Writer(ctx), 3, func(tx context.Context) ([]string, error) {
		guard := db.Table(s.cursor).WhereEq("id", 1)
		c, err := guard.LockForUpdate().First[cursor](tx)
		if err != nil {
			return nil, err
		}
		// Capture eligibility once. Locking reads also see the current state
		// inside a host's MySQL repeatable-read transaction.
		q := s.ready(tx).Select("id", readyAt).LockForUpdate()
		batch, next, err := dispatchBatch(tx, q, c, limit)
		if err != nil || len(batch) == 0 {
			return nil, err
		}
		if _, err := guard.Update(tx, db.Values{
			lastID: next.LastID, lastAt: next.LastAt, endID: next.EndID, endAt: next.EndAt,
		}); err != nil {
			return nil, err
		}
		ids := make([]string, len(batch))
		for i, p := range batch {
			ids[i] = p.ID
		}
		return ids, nil
	})
}

// Bound each pass at the last ready row so continuous arrivals cannot prevent
// a retry. A short tail can wrap once, without selecting the same row twice.
func dispatchBatch(ctx context.Context, q *db.Query, c cursor, limit int) ([]position, cursor, error) {
	var tail []position
	if c.LastID != "" {
		remaining := q.WhereGroup(func(q *db.Query) *db.Query {
			return q.WhereGt(readyAt, c.LastAt).OrWhereGroup(func(same *db.Query) *db.Query {
				return same.WhereEq(readyAt, c.LastAt).WhereGt("id", c.LastID)
			})
		})
		var err error
		tail, err = through(remaining, c.EndAt, c.EndID).Limit(limit).Get[position](ctx)
		if err != nil {
			return nil, cursor{}, err
		}
		if len(tail) == limit {
			return tail, c.advance(tail), nil
		}
	}

	end, err := q.OrderByDesc(readyAt).OrderByDesc("id").First[position](ctx)
	if db.IsNotFound(err) {
		return nil, cursor{}, nil
	}
	if err != nil {
		return nil, cursor{}, err
	}
	until := end
	if len(tail) != 0 {
		until = position{ID: c.LastID, ReadyAt: c.LastAt}
	}
	head, err := through(q, until.ReadyAt, until.ID).Limit(limit - len(tail)).Get[position](ctx)
	if err != nil {
		return nil, cursor{}, err
	}
	if len(head) == 0 {
		return tail, c.advance(tail), nil
	}
	// Keep each returned batch sorted, but save the last row actually visited.
	next := cursor{EndAt: end.ReadyAt, EndID: end.ID}
	return append(head, tail...), next.advance(head), nil
}

func (c cursor) advance(batch []position) cursor {
	if n := len(batch); n > 0 {
		c.LastID, c.LastAt = batch[n-1].ID, batch[n-1].ReadyAt
	}
	return c
}

func through(q *db.Query, at int64, id string) *db.Query {
	return q.WhereGroup(func(q *db.Query) *db.Query {
		return q.WhereLt(readyAt, at).OrWhereGroup(func(same *db.Query) *db.Query {
			return same.WhereEq(readyAt, at).WhereLe("id", id)
		})
	}).OrderBy(readyAt).OrderBy("id")
}
