package keystore

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/assurrussa/api"
	"go.laravel.com/db"
)

const (
	issue  = "issue"
	rotate = "rotate"
)

// api.OperationReceipt deliberately omits the fingerprint from its JSON
// representation. Store it separately so restart and replay preserve identity.
type operation struct {
	Fingerprint [32]byte             `json:"fingerprint"`
	Receipt     api.OperationReceipt `json:"receipt"`
	Rotation    Rotation             `json:"rotation"`
}

// Use integer nanoseconds for duration fields. Laravel's db.JSON uses
// encoding/json/v2, which deliberately has no default time.Duration format.
type operationJSON operation

func (op operation) MarshalJSON() ([]byte, error) {
	return json.Marshal(operationJSON(op))
}

func (op *operation) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, (*operationJSON)(op))
}

func (s *Store) entry(ctx context.Context, id string) (operation, error) {
	if !validID(id) {
		return operation{}, api.ErrInvalid
	}
	for _, c := range id {
		if c < '!' || c > '~' {
			return operation{}, api.ErrInvalid
		}
	}
	op, err := read[operation](ctx, byID(s.operations, id))
	if err != nil {
		return operation{}, err
	}
	if op.Receipt.ID != id {
		return operation{}, api.ErrUnavailable
	}
	op.Receipt.Fingerprint = op.Fingerprint
	return op, nil
}

// Operation returns immutable proof of a mutation, without any secret. Policy
// changes on a replay are rejected here as well as under the mutation lock
// because api.Service checks this method before calling RotateOnce.
// A missing policy requests immediate rotation. To read a receipt without
// knowing the original policy, first call r, err := s.Rotation(ctx, id),
// then call s.Operation(WithRotation(ctx, r.Policy), id) on success.
func (s *Store) Operation(ctx context.Context, id string) (api.OperationReceipt, error) {
	op, err := s.entry(ctx, id)
	if err != nil {
		return api.OperationReceipt{}, err
	}
	p, _ := RotationPolicy(ctx)
	if op.Receipt.Kind == rotate && op.Rotation.Policy != p {
		return api.OperationReceipt{}, api.ErrConflict
	}
	return op.Receipt, nil
}

type mutation struct {
	kind       string
	spec       *api.OperationSpec
	credential api.Credential
	version    api.SecretVersion
	expected   int64
	timed      bool
	ttl        time.Duration
	overlap    time.Duration
	at         time.Time
}

type result struct {
	credential api.Credential
	version    api.SecretVersion
	receipt    api.OperationReceipt
	applied    bool
}

// Issue stores the provided version with its original lifetime.
func (s *Store) Issue(ctx context.Context, c api.Credential, v api.SecretVersion) error {
	_, err := s.run(ctx, mutation{kind: issue, credential: c, version: v})
	return err
}

// IssueWithLifetime measures the lifetime after the write lock is acquired.
func (s *Store) IssueWithLifetime(ctx context.Context, c api.Credential, v api.SecretVersion, ttl time.Duration,
) (api.Credential, api.SecretVersion, error) {
	r, err := s.run(ctx, mutation{kind: issue, credential: c, version: v, timed: true, ttl: ttl})
	return r.credential, r.version, err
}

// IssueOnce commits the grant, version and replay receipt atomically.
func (s *Store) IssueOnce(ctx context.Context, spec api.OperationSpec, c api.Credential, v api.SecretVersion, ttl time.Duration,
) (api.OperationReceipt, bool, error) {
	r, err := s.run(ctx, mutation{kind: issue, credential: c, version: v, timed: true, ttl: ttl, spec: &spec})
	return r.receipt, r.applied, err
}

// Rotate rotates immediately using the supplied absolute clock and lifetime.
func (s *Store) Rotate(ctx context.Context, id string, expected int64, v api.SecretVersion, grace time.Duration, at time.Time,
) (api.Credential, error) {
	r, err := s.run(ctx, mutation{
		kind: rotate, credential: api.Credential{ID: id}, version: v, expected: expected, overlap: grace, at: at,
	})
	return r.credential, err
}

// RotateWithLifetime assigns the lifetime after acquiring the write lock.
func (s *Store) RotateWithLifetime(ctx context.Context, id string, expected int64, v api.SecretVersion, ttl, grace time.Duration,
) (api.Credential, api.SecretVersion, error) {
	r, err := s.run(ctx, mutation{
		kind: rotate, credential: api.Credential{ID: id}, version: v, expected: expected, overlap: grace, timed: true, ttl: ttl,
	})
	return r.credential, r.version, err
}

// RotateOnce accepts WithRotation policies and commits the new version,
// pending transition if any, and replay receipt as a single mutation.
func (s *Store) RotateOnce(ctx context.Context, spec api.OperationSpec, id string, expected int64,
	v api.SecretVersion, ttl, grace time.Duration,
) (api.OperationReceipt, bool, error) {
	r, err := s.run(ctx, mutation{
		kind: rotate, credential: api.Credential{ID: id}, version: v, expected: expected, overlap: grace,
		timed: true, ttl: ttl, spec: &spec,
	})
	return r.receipt, r.applied, err
}

func (s *Store) run(ctx context.Context, m mutation) (result, error) {
	var r result
	err := s.write(ctx, func(tx context.Context) error {
		if m.spec != nil {
			receipt, err := s.Operation(tx, m.spec.ID)
			if err == nil {
				if receipt.Kind != m.kind || receipt.Fingerprint != m.spec.Fingerprint {
					return api.ErrConflict
				}
				r = result{receipt: receipt}
				return nil
			}
			if !errors.Is(err, api.ErrNotFound) {
				return err
			}
		}
		var err error
		r, err = s.apply(tx, m)
		return err
	})
	if err != nil {
		return result{}, err
	}
	return r, nil
}

func (m *mutation) prepare(now time.Time) error {
	c, v := m.credential, m.version
	if !validID(c.ID) || !validID(v.ID) || v.CredentialID != c.ID || v.NonExpiring != v.ExpiresAt.IsZero() {
		return api.ErrInvalid
	}
	if m.timed {
		if m.ttl < 0 || (m.ttl == 0) != v.NonExpiring {
			return api.ErrInvalid
		}
		m.at, m.version.CreatedAt = now, now
		if !v.NonExpiring {
			m.version.ExpiresAt = now.Add(m.ttl)
		}
		if m.kind == issue {
			m.credential.CreatedAt = now
		}
	}
	if m.kind == issue {
		if c.Generation != 1 || v.Generation != 1 || !validID(c.ClientID) || c.RevokedAt != nil {
			return api.ErrInvalid
		}
	} else if m.expected < 1 || m.expected == math.MaxInt64 || v.Generation != m.expected+1 || m.at.IsZero() {
		return api.ErrInvalid
	}
	return nil
}

func (s *Store) apply(ctx context.Context, m mutation) (result, error) {
	if err := m.prepare(s.Now()); err != nil {
		return result{}, err
	}
	var rot Rotation
	var err error
	v := m.version
	if m.kind == issue {
		err = s.insertGrant(ctx, m.credential, v.ID)
	} else {
		m.credential, rot, err = s.startRotation(ctx, m)
		if rot.State == Waiting {
			v.NonExpiring, v.ExpiresAt = false, rot.HardDeadline
		}
	}
	if err != nil {
		return result{}, err
	}
	err = db.Table(s.versions).Insert(ctx, db.Values{"id": key(v.ID), grantColumn: key(v.CredentialID), payload: db.NewJSON(v)})
	if err != nil {
		return result{}, err
	}
	r := result{credential: m.credential, version: m.version, applied: true}
	if m.spec != nil {
		r.receipt = m.receipt()
		entry := operation{Fingerprint: m.spec.Fingerprint, Receipt: r.receipt, Rotation: rot}
		err = db.Table(s.operations).Insert(ctx, db.Values{
			"id": key(m.spec.ID), grantColumn: key(v.CredentialID), versionID: key(v.ID),
			state: string(rot.State), payload: db.NewJSON(entry),
		})
	}
	return r, err
}

func (m mutation) receipt() api.OperationReceipt {
	v := m.version
	return api.OperationReceipt{
		ID: m.spec.ID, Fingerprint: m.spec.Fingerprint, Kind: m.kind, Credential: m.credential, CommittedAt: m.at,
		Version: api.SecretVersionInfo{
			ID: v.ID, CredentialID: v.CredentialID, Generation: v.Generation,
			CreatedAt: v.CreatedAt, ExpiresAt: v.ExpiresAt, NonExpiring: v.NonExpiring,
		},
	}
}

func (s *Store) insertGrant(ctx context.Context, c api.Credential, current string) error {
	client, err := s.Client(ctx, c.ClientID)
	if err != nil {
		return err
	}
	if client.Banned {
		return api.ErrForbidden
	}
	for _, scope := range c.Scopes {
		if !slices.Contains(client.Scopes, scope) {
			return api.ErrForbidden
		}
	}
	return db.Table(s.credentials).Insert(ctx, db.Values{
		"id": key(c.ID), clientID: key(c.ClientID), payload: db.NewJSON(grant{Credential: c, Current: current}),
	})
}
