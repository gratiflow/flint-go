package keystore

import (
	"context"
	"time"

	"github.com/assurrussa/api"
	"go.laravel.com/db"
)

func (s *Store) startRotation(ctx context.Context, m mutation) (api.Credential, Rotation, error) {
	policy, _ := RotationPolicy(ctx)
	if err := policy.Validate(m.overlap); err != nil || (m.spec == nil && policy.Timeout != 0) {
		return api.Credential{}, Rotation{}, api.ErrInvalid
	}
	g, err := read[grant](ctx, byID(s.credentials, m.credential.ID))
	if err != nil {
		return api.Credential{}, Rotation{}, err
	}
	client, err := s.Client(ctx, g.Credential.ClientID)
	if err != nil {
		return api.Credential{}, Rotation{}, err
	}
	if client.Banned {
		return api.Credential{}, Rotation{}, api.ErrForbidden
	}
	if g.Credential.RevokedAt != nil || g.Credential.Generation != m.expected || g.Pending != "" {
		return api.Credential{}, Rotation{}, api.ErrConflict
	}
	g.Credential.Generation = m.version.Generation
	r := m.rotation(g, policy)
	if r.State == Waiting {
		g.Pending = r.OperationID
	} else {
		if err := s.shorten(ctx, r, m.at); err != nil {
			return api.Credential{}, Rotation{}, err
		}
		g.Current = r.VersionID
	}
	return g.Credential, r, update(ctx, s.credentials, g.Credential.ID, g)
}

func (m mutation) rotation(g grant, p Policy) Rotation {
	r := Rotation{
		CredentialID: g.Credential.ID, ClientID: g.Credential.ClientID, VersionID: m.version.ID, PreviousID: g.Current,
		State: Waiting, Policy: p, Overlap: m.overlap, StartedAt: m.at,
	}
	if m.spec != nil {
		r.OperationID = m.spec.ID
	}
	if p.Confirmation == Immediate {
		r.State, r.FinishedAt = Confirmed, m.at
		return r
	}
	r.Deadline = m.at.Add(p.Timeout)
	r.HardDeadline = r.Deadline.Add(p.Extension)
	if !m.version.NonExpiring && m.version.ExpiresAt.Before(r.HardDeadline) {
		r.HardDeadline = m.version.ExpiresAt
		if r.HardDeadline.Before(r.Deadline) {
			r.Deadline = r.HardDeadline
		}
	}
	return r
}

// shorten only touches the immediately preceding version. A finite expiry
// (including a retirement deadline) is never advanced or removed.
func (s *Store) shorten(ctx context.Context, r Rotation, now time.Time) error {
	v, err := read[api.SecretVersion](ctx, byID(s.versions, r.PreviousID))
	if err != nil {
		return err
	}
	if v.ID != r.PreviousID || v.CredentialID != r.CredentialID {
		return api.ErrConflict
	}
	if r.Policy.Strategy == OnIssue {
		now = r.StartedAt
	}
	deadline := now.Add(r.Overlap)
	if !v.NonExpiring && !deadline.Before(v.ExpiresAt) {
		return nil
	}
	v.NonExpiring, v.ExpiresAt = false, deadline
	return update(ctx, s.versions, v.ID, v)
}

// Rotation returns the recorded transition, including a waiting transition
// whose secret has already expired and is waiting for a timeout sweep.
func (s *Store) Rotation(ctx context.Context, opID string) (Rotation, error) {
	entry, err := s.entry(ctx, opID)
	if err != nil {
		return Rotation{}, err
	}
	if entry.Receipt.Kind != rotate {
		return Rotation{}, api.ErrNotFound
	}
	return entry.Rotation, nil
}

// RotationForVersion resolves a version to its rotation. Initial versions
// and non-idempotent operations have no rotation record.
func (s *Store) RotationForVersion(ctx context.Context, version string) (Rotation, error) {
	q := db.Table(s.operations).WhereEq(versionID, key(version))
	op, err := read[operation](ctx, q)
	if err != nil {
		return Rotation{}, err
	}
	if op.Receipt.Kind != rotate {
		return Rotation{}, api.ErrNotFound
	}
	return op.Rotation, nil
}

// PendingForCredential returns the one outstanding transition on a grant.
func (s *Store) PendingForCredential(ctx context.Context, id string) (Rotation, error) {
	q := db.Table(s.operations).WhereEq(grantColumn, key(id)).WhereEq(state, string(Waiting))
	op, err := read[operation](ctx, q)
	return op.Rotation, err
}

// Pending returns waiting transitions in version ID order. Pass the last
// VersionID as after to advance through a sweep, even after handling a page.
func (s *Store) Pending(ctx context.Context, after string, limit int) ([]Rotation, error) {
	q := db.Table(s.operations).WhereEq(state, string(Waiting))
	rows, err := page[operation](ctx, q, versionID, after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Rotation, len(rows))
	for i, row := range rows {
		out[i] = row.Rotation
	}
	return out, nil
}

// Confirm records one trusted acknowledgement. A matching replay never
// restarts the overlap. A late acknowledgement commits the rollback and
// returns its result together with api.ErrConflict.
func (s *Store) Confirm(ctx context.Context, opID, version string, method Method) (Rotation, error) {
	if method != Host && method != Operator && method != FirstSuccess {
		return Rotation{}, api.ErrInvalid
	}
	return s.settle(ctx, opID, version, method, "")
}

// Resolve applies a deadline check, custom decision or delivery cancellation.
// Automatic is safe to run concurrently and reports the committed outcome.
func (s *Store) Resolve(ctx context.Context, opID, version string, decision Decision) (Rotation, error) {
	if decision != Automatic && decision != Accept && decision != Cancel {
		return Rotation{}, api.ErrInvalid
	}
	return s.settle(ctx, opID, version, "", decision)
}

func (s *Store) settle(ctx context.Context, opID, version string, method Method, decision Decision) (Rotation, error) {
	var result Rotation
	var rejected error
	err := s.write(ctx, func(tx context.Context) error {
		entry, err := s.entry(tx, opID)
		if err != nil {
			return err
		}
		r := entry.Rotation
		if entry.Receipt.Kind != rotate || r.VersionID != version {
			return api.ErrConflict
		}
		now := s.Now()
		result, rejected = r.transition(now, method, decision)
		if r.State == result.State {
			return nil
		}
		g, err := read[grant](tx, byID(s.credentials, r.CredentialID))
		if err != nil {
			return err
		}
		if g.Credential.RevokedAt != nil {
			return api.ErrConflict
		}
		return s.finish(tx, g, entry, result.State, result.ConfirmedBy, now)
	})
	if err != nil {
		return Rotation{}, err
	}
	return result, rejected
}

func (r Rotation) transition(now time.Time, method Method, decision Decision) (Rotation, error) {
	if r.State != Waiting {
		if decision == Automatic || (decision == Cancel && r.State == RolledBack) ||
			(method != "" && r.State == Confirmed && r.ConfirmedBy == method) ||
			(decision == Accept && r.State == Confirmed && r.Policy.Fallback == Custom && !r.FinishedAt.Before(r.Deadline)) {
			return r, nil
		}
		return r, api.ErrConflict
	}
	if !now.Before(r.HardDeadline) || decision == Cancel {
		r.State, r.FinishedAt = RolledBack, now
		if method != "" || decision == Accept {
			return r, api.ErrConflict
		}
		return r, nil
	}
	if decision == Automatic {
		return r, nil
	}
	customWindow := r.Policy.Fallback == Custom && !now.Before(r.Deadline)
	if decision == Accept {
		if !customWindow {
			return r, api.ErrForbidden
		}
		method = Host
	} else if customWindow || !r.Policy.allows(method) {
		return r, api.ErrForbidden
	}
	r.State, r.FinishedAt, r.ConfirmedBy = Confirmed, now, method
	return r, nil
}

func (p Policy) allows(method Method) bool {
	return method == p.Confirmation || (p.Confirmation == Explicit && (method == Operator || method == Host))
}

func (s *Store) finish(ctx context.Context, g grant, entry operation, outcome State, method Method, now time.Time) error {
	r := entry.Rotation
	if r.State != Waiting || g.Pending != r.OperationID || g.Current != r.PreviousID || g.Credential.ID != r.CredentialID ||
		g.Credential.Generation != entry.Receipt.Version.Generation {
		return api.ErrConflict
	}
	if outcome == Confirmed {
		if err := s.promote(ctx, entry, now); err != nil {
			return err
		}
		g.Current = r.VersionID
	} else {
		// Keep the primary key reserved, but remove all verification material.
		if err := update(ctx, s.versions, r.VersionID, api.SecretVersion{}); err != nil {
			return err
		}
	}
	g.Pending = ""
	if err := update(ctx, s.credentials, g.Credential.ID, g); err != nil {
		return err
	}
	r.State, r.FinishedAt, r.ConfirmedBy = outcome, now, method
	entry.Rotation = r
	n, err := byID(s.operations, r.OperationID).WhereEq(state, string(Waiting)).Update(ctx, db.Values{
		state: string(outcome), payload: db.NewJSON(entry),
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return api.ErrConflict
	}
	return nil
}

func (s *Store) promote(ctx context.Context, entry operation, now time.Time) error {
	r := entry.Rotation
	v, err := read[api.SecretVersion](ctx, byID(s.versions, r.VersionID))
	if err != nil {
		return err
	}
	if v.ID != r.VersionID || v.CredentialID != r.CredentialID || !now.Before(v.ExpiresAt) {
		return api.ErrConflict
	}
	if err := s.shorten(ctx, r, now); err != nil {
		return err
	}
	// Remove only the temporary confirmation cap, preserving the absolute
	// lifetime assigned at issuance, even when delivery took a long time.
	v.NonExpiring, v.ExpiresAt = entry.Receipt.Version.NonExpiring, entry.Receipt.Version.ExpiresAt
	return update(ctx, s.versions, v.ID, v)
}
