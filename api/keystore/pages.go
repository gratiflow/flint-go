package keystore

import (
	"context"

	"github.com/assurrussa/api"
	"go.laravel.com/db"
)

func encodedIDs(ids []string) ([]string, error) {
	if len(ids) > 1000 {
		return nil, api.ErrInvalid
	}
	encoded := make([]string, len(ids))
	for i, id := range ids {
		if !validID(id) {
			return nil, api.ErrInvalid
		}
		encoded[i] = key(id)
	}
	return encoded, nil
}

// CredentialsForClients returns a page per client, each ordered by ID after
// the same cursor. The combined requested page sizes cannot exceed 1000.
func (s *Store) CredentialsForClients(
	ctx context.Context, clients []string, after string, limit int,
) (map[string][]api.Credential, error) {
	if limit < 1 || limit > 1000 || len(clients) > 1000/limit || len(after) > 128 {
		return nil, api.ErrInvalid
	}
	ids, err := encodedIDs(clients)
	if err != nil {
		return nil, err
	}
	pages := make(map[string][]api.Credential, len(clients))
	// LimitPer uses a window that cannot lock the underlying rows. Keep
	// current reads in host transactions and a simple limit for one client.
	if len(clients) <= 1 || db.InTransaction(ctx) {
		for _, id := range clients {
			pages[id], err = s.Credentials(ctx, id, after, limit)
			if err != nil {
				return nil, err
			}
		}
		return pages, nil
	}
	q := db.Table(s.credentials).WhereIn(clientID, ids).LimitPer(clientID)
	grants, err := page[grant](ctx, q, "id", after, limit)
	if err != nil {
		return nil, err
	}
	for _, id := range clients {
		pages[id] = []api.Credential{}
	}
	for _, g := range grants {
		id := g.Credential.ClientID
		pages[id] = append(pages[id], g.Credential)
	}
	return pages, nil
}

// PendingForCredentials returns waiting rotations keyed by credential ID for
// up to 1000 credentials. Credentials without a waiting rotation are omitted.
func (s *Store) PendingForCredentials(ctx context.Context, credentials []string) (map[string]Rotation, error) {
	ids, err := encodedIDs(credentials)
	if err != nil {
		return nil, err
	}
	pending := make(map[string]Rotation)
	if len(ids) == 0 {
		return pending, nil
	}
	q := db.Table(s.operations).WhereEq(state, string(Waiting)).WhereIn(grantColumn, ids)
	if db.InTransaction(ctx) {
		q = q.LockForUpdate()
	}
	rows, err := q.Select(payload).Get[db.JSON[operation]](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		rotation := row.V.Rotation
		pending[rotation.CredentialID] = rotation
	}
	return pending, nil
}
