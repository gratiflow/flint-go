package keystore

import (
	"context"
	"time"

	"github.com/assurrussa/api"
	"go.laravel.com/db"
)

// Current is the last accepted version. Credential.Generation is the highest
// generation ever issued and does not decrease when a pending version is
// withdrawn, so an old compare-and-swap request cannot become valid again.
type grant struct {
	Credential api.Credential
	Current    string
	Pending    string
}

// CreateClient inserts a new service identity.
func (s *Store) CreateClient(ctx context.Context, client api.Client) error {
	if !validID(client.ID) {
		return api.ErrInvalid
	}
	return s.write(ctx, func(tx context.Context) error {
		return db.Table(s.clients).Insert(tx, db.Values{"id": key(client.ID), payload: db.NewJSON(client)})
	})
}

// Client returns the current integration settings.
func (s *Store) Client(ctx context.Context, id string) (api.Client, error) {
	return read[api.Client](ctx, byID(s.clients, id))
}

// Clients lists a page ordered by client ID.
func (s *Store) Clients(ctx context.Context, after string, limit int) ([]api.Client, error) {
	return page[api.Client](ctx, db.Table(s.clients), "id", after, limit)
}

// SetClientScopes changes the upper bound on every credential of a client.
func (s *Store) SetClientScopes(ctx context.Context, id string, scopes []string) error {
	return s.write(ctx, func(tx context.Context) error {
		client, err := s.Client(tx, id)
		if err != nil {
			return err
		}
		client.Scopes = scopes
		return update(tx, s.clients, id, client)
	})
}

// SetClientBanned disables all credentials and withdraws pending versions.
// Lifting the ban does not restore such versions or undo explicit revocation.
func (s *Store) SetClientBanned(ctx context.Context, id string, banned bool) error {
	return s.write(ctx, func(tx context.Context) error {
		client, err := s.Client(tx, id)
		if err != nil {
			return err
		}
		client.Banned = banned
		if err = update(tx, s.clients, id, client); err != nil || !banned {
			return err
		}
		return s.disableGrants(tx, id, nil)
	})
}

// Credential returns the grant, including its latest issued generation.
func (s *Store) Credential(ctx context.Context, id string) (api.Credential, error) {
	g, err := read[grant](ctx, byID(s.credentials, id))
	return g.Credential, err
}

// Credentials lists a page of grants for a single integration.
func (s *Store) Credentials(ctx context.Context, client, after string, limit int) ([]api.Credential, error) {
	query := db.Table(s.credentials).WhereEq(clientID, key(client))
	grants, err := page[grant](ctx, query, "id", after, limit)
	if err != nil {
		return nil, err
	}
	rows := make([]api.Credential, len(grants))
	for i, g := range grants {
		rows[i] = g.Credential
	}
	return rows, nil
}

// Revoke permanently disables all versions of one grant.
func (s *Store) Revoke(ctx context.Context, id string, at time.Time) error {
	if !validID(id) || at.IsZero() {
		return api.ErrInvalid
	}
	return s.write(ctx, func(tx context.Context) error {
		g, err := read[grant](tx, byID(s.credentials, id))
		if err != nil {
			return err
		}
		if g.Credential.RevokedAt != nil {
			return api.ErrConflict
		}
		return s.disableGrant(tx, g, &at)
	})
}

// RevokeAll permanently disables all existing grants of one integration.
func (s *Store) RevokeAll(ctx context.Context, client string, at time.Time) error {
	if !validID(client) || at.IsZero() {
		return api.ErrInvalid
	}
	return s.write(ctx, func(tx context.Context) error {
		if _, err := s.Client(tx, client); err != nil {
			return err
		}
		return s.disableGrants(tx, client, &at)
	})
}

func (s *Store) disableGrants(ctx context.Context, client string, at *time.Time) error {
	query := db.Table(s.credentials).WhereEq(clientID, key(client)).LockForUpdate().Select(payload)
	rows, err := query.Get[db.JSON[grant]](ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.V.Credential.RevokedAt != nil || (at == nil && row.V.Pending == "") {
			continue
		}
		if err := s.disableGrant(ctx, row.V, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) disableGrant(ctx context.Context, g grant, at *time.Time) error {
	g.Credential.RevokedAt = at
	if g.Pending != "" {
		entry, err := s.entry(ctx, g.Pending)
		if err != nil {
			return err
		}
		return s.finish(ctx, g, entry, Revoked, "", s.Now())
	}
	return update(ctx, s.credentials, g.Credential.ID, g)
}

type recordRow struct {
	Client  db.JSON[api.Client]        `db:"client"`
	Grant   db.JSON[grant]             `db:"access_grant"`
	Version db.JSON[api.SecretVersion] `db:"secret_version"`
}

func (s *Store) records() *db.Query {
	return db.Table(s.versions+" as v").
		Join(s.credentials+" as g", "g.id", "=", "v.credential_id").
		Join(s.clients+" as c", "c.id", "=", "g.client_id").
		Select("c.payload as client", "g.payload as access_grant", "v.payload as secret_version")
}

func (r recordRow) active(now time.Time) (api.Record, bool) {
	rec := api.Record{Client: r.Client.V, Credential: r.Grant.V.Credential, Secret: r.Version.V}
	if rec.Client.Banned || rec.Credential.RevokedAt != nil || rec.Credential.ClientID != rec.Client.ID ||
		rec.Secret.CredentialID != rec.Credential.ID || rec.Secret.NonExpiring != rec.Secret.ExpiresAt.IsZero() ||
		(!rec.Secret.NonExpiring && !now.Before(rec.Secret.ExpiresAt)) {
		return api.Record{}, false
	}
	return rec, true
}

// Lookup reads the version, grant and client from one primary statement.
// A pending secret is stored with its hard deadline as its effective expiry,
// so an absent worker cannot keep an unconfirmed version alive.
func (s *Store) Lookup(ctx context.Context, id string) (api.Record, error) {
	if !validID(id) {
		return api.Record{}, api.ErrInvalid
	}
	row, err := currentRead(ctx, s.records()).WhereEq("v.id", key(id)).First[recordRow](db.Writer(ctx))
	if db.IsNotFound(err) {
		return api.Record{}, api.ErrNotFound
	}
	if err != nil {
		return api.Record{}, err
	}
	rec, ok := row.active(s.Now())
	if !ok || rec.Secret.ID != id {
		return api.Record{}, api.ErrNotFound
	}
	return rec, nil
}

// Snapshot returns active versions from the same join used by Lookup.
func (s *Store) Snapshot(ctx context.Context) (map[string]api.Record, error) {
	rows, err := currentRead(ctx, s.records()).Get[recordRow](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	records := make(map[string]api.Record, len(rows))
	now := s.Now()
	for _, row := range rows {
		if rec, ok := row.active(now); ok {
			records[rec.Secret.ID] = rec
		}
	}
	return records, nil
}
