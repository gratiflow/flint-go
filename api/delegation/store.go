package delegation

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"regexp"
	"time"
	"unicode/utf8"

	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/internal/panel"
)

var (
	_           Ledger = (*Store)(nil)
	storePrefix        = regexp.MustCompile(`^[a-z][a-z0-9_]{0,38}$`)
	storeDigest        = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const (
	consentStage = "consent"
	codeStage    = "code"
	tokenStage   = "token"
	closedStage  = "closed"
)

// Store persists delegated authorizations on the Laravel Go primary connection
// selected by the host context. Pass only domain-separated SHA-256 hex digests
// for consent handles, codes and access tokens.
type Store struct {
	prefix string
	table  string
	guard  string
}

// NewStore selects an installation. An empty prefix defaults to flint_.
// Register Migration with the host before using the store.
func NewStore(prefix string) (*Store, error) {
	if prefix == "" {
		prefix = "flint_"
	}
	if !storePrefix.MatchString(prefix) {
		return nil, ErrInvalid
	}
	return &Store{prefix: prefix, table: prefix + "oauth_intents", guard: prefix + "oauth_guard"}, nil
}

type storedIntent struct {
	Intent    Intent    `json:"intent"`
	CodeUntil time.Time `json:"codeUntil"`
}

type ledgerRow struct {
	Stage   string                `db:"stage"`
	Payload db.JSON[storedIntent] `db:"payload"`
}

// A write-first transaction serializes all transitions with revocation,
// including new consent handles which do not have a row to lock yet.
func (s *Store) write(ctx context.Context, fn func(context.Context) error) error {
	err := db.TransactionWithAttempts(db.Writer(ctx), 3, func(tx context.Context) error {
		n, err := db.Table(s.guard).WhereEq("id", 1).Increment(tx, "revision", 1)
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("delegation: missing ledger serialization row")
		}
		return fn(tx)
	})
	if db.IsUniqueViolation(err) {
		return ErrInvalidGrant
	}
	return err
}

// Use a current read even in a MySQL host transaction with an older snapshot.
// PostgreSQL can report a serialization failure. SQLite uses BEGIN IMMEDIATE.
func ledgerRead(ctx context.Context, q *db.Query) *db.Query {
	if db.InTransaction(ctx) {
		return q.LockForUpdate()
	}
	return q
}

func lookupIntent(ctx context.Context, q *db.Query) (ledgerRow, error) {
	row, err := ledgerRead(ctx, q).Select(stageColumn, payloadColumn).First[ledgerRow](db.Writer(ctx))
	if db.IsNotFound(err) {
		return ledgerRow{}, ErrInvalidGrant
	}
	return row, err
}

// Length-prefixed hashes preserve exact case and tuple boundaries under
// case-insensitive database collations, even for long host subjects.
func ledgerKey(parts ...string) string {
	var data []byte
	for _, part := range parts {
		data = binary.BigEndian.AppendUint64(data, uint64(len(part)))
		data = append(data, part...)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ownerKey(issuer, audience string, owner panel.Principal) string {
	return ledgerKey(issuer, audience, "owner", owner.Namespace, owner.Subject)
}

// Fixed-width UTC preserves nanosecond ordering for pruning across drivers.
func pruneAt(t time.Time) string {
	return t.UTC().Format("20060102150405.000000000")
}

func validLedgerStrings(parts ...string) bool {
	for _, part := range parts {
		if part == "" || !utf8.ValidString(part) {
			return false
		}
	}
	return true
}

func validIntent(intent Intent) bool {
	g := intent.Grant
	return g.Owner.Valid() && !g.ExpiresAt.IsZero() && utf8.ValidString(intent.State) &&
		validLedgerStrings(g.Issuer, g.Audience, g.ClientID, g.CredentialID, g.Owner.Subject, g.Epoch,
			intent.RedirectURI, intent.Challenge, intent.Registration) &&
		len(g.Scopes) > 0 && validLedgerStrings(g.Scopes...)
}

// Begin records a pending consent for an authenticated owner.
func (s *Store) Begin(ctx context.Context, requestDigest string, intent Intent) error {
	if !storeDigest.MatchString(requestDigest) || !validIntent(intent) {
		return ErrInvalid
	}
	g := intent.Grant
	return s.write(ctx, func(tx context.Context) error {
		return db.Table(s.table).Insert(tx, db.Values{
			requestColumn: requestDigest, stageColumn: consentStage, ownerColumn: ownerKey(g.Issuer, g.Audience, g.Owner),
			clientColumn: ledgerKey(g.ClientID), payloadColumn: db.NewJSON(storedIntent{Intent: intent}),
			pruneColumn: pruneAt(g.ExpiresAt),
		})
	})
}

func closeIntents(ctx context.Context, q *db.Query) error {
	// Keep digest tombstones until expiry, without retaining client state.
	_, err := q.Update(ctx, db.Values{stageColumn: closedStage, payloadColumn: db.NewJSON(storedIntent{})})
	return err
}

// Decide consumes a pending consent once. An empty code digest records denial.
func (s *Store) Decide(ctx context.Context, requestDigest string, owner panel.Principal,
	codeDigest string, now, codeExpiry time.Time,
) (Intent, error) {
	if !storeDigest.MatchString(requestDigest) || !owner.Valid() || now.IsZero() ||
		codeDigest != "" && (!storeDigest.MatchString(codeDigest) || !codeExpiry.After(now)) {
		return Intent{}, ErrInvalid
	}
	var result Intent
	err := s.write(ctx, func(tx context.Context) error {
		q := db.Table(s.table).WhereEq(requestColumn, requestDigest).WhereEq(stageColumn, consentStage)
		row, err := lookupIntent(tx, q)
		if err != nil {
			return err
		}
		result = row.Payload.V.Intent
		if result.Grant.Owner != owner || !now.Before(result.Grant.ExpiresAt) {
			return ErrInvalidGrant
		}
		if codeDigest == "" {
			return closeIntents(tx, q)
		}
		result.Grant.ExpiresAt = codeExpiry
		record := storedIntent{Intent: result, CodeUntil: codeExpiry}
		record.Intent.State = ""
		_, err = q.Update(tx, db.Values{
			stageColumn: codeStage, codeColumn: codeDigest, pruneColumn: pruneAt(codeExpiry), payloadColumn: db.NewJSON(record),
		})
		return err
	})
	if err != nil {
		return Intent{}, err
	}
	return result, nil
}

func (s *Store) readCode(ctx context.Context, codeDigest string, now time.Time) (ledgerRow, error) {
	q := db.Table(s.table).WhereEq(codeColumn, codeDigest).WhereIn(stageColumn, []string{codeStage, tokenStage})
	row, err := lookupIntent(ctx, q)
	if err != nil {
		return ledgerRow{}, err
	}
	// A redeemed code remains identifiable until its bearer expires.
	// Code still returns the original deadline for the first exchange.
	if !now.Before(row.Payload.V.CodeUntil) &&
		(row.Stage != tokenStage || !now.Before(row.Payload.V.Intent.Grant.ExpiresAt)) {
		return ledgerRow{}, ErrInvalidGrant
	}
	return row, nil
}

// Code returns the original code lifetime even after redemption, so the
// caller can verify the client, redirect URI and PKCE before handling replay.
func (s *Store) Code(ctx context.Context, codeDigest string, now time.Time) (Intent, error) {
	if !storeDigest.MatchString(codeDigest) || now.IsZero() {
		return Intent{}, ErrInvalid
	}
	row, err := s.readCode(ctx, codeDigest, now)
	if err != nil {
		return Intent{}, err
	}
	intent := row.Payload.V.Intent
	intent.Grant.ExpiresAt = row.Payload.V.CodeUntil
	return intent, nil
}

// RejectCode invalidates a verified code after a failed authorization check.
// The same decision closes any exchange which won a race with this rejection.
func (s *Store) RejectCode(ctx context.Context, codeDigest string) error {
	if !storeDigest.MatchString(codeDigest) {
		return ErrInvalid
	}
	return s.write(ctx, func(tx context.Context) error {
		q := db.Table(s.table).WhereEq(codeColumn, codeDigest).WhereIn(stageColumn, []string{codeStage, tokenStage})
		return closeIntents(tx, q)
	})
}

// Exchange atomically issues a bearer or revokes the earlier issuance on
// verified replay. Call only after validating the binding returned by Code.
// If the host wraps Exchange in a transaction, it must commit on a rejected
// replay too. Rolling back the outer transaction undoes revocation.
func (s *Store) Exchange(ctx context.Context, codeDigest, tokenDigest string, now, tokenExpiry time.Time) (Intent, error) {
	if !storeDigest.MatchString(codeDigest) || !storeDigest.MatchString(tokenDigest) ||
		now.IsZero() || !tokenExpiry.After(now) {
		return Intent{}, ErrInvalid
	}
	var result Intent
	var replay bool
	err := s.write(ctx, func(tx context.Context) error {
		row, err := s.readCode(tx, codeDigest, now)
		if err != nil {
			return err
		}
		q := db.Table(s.table).WhereEq(codeColumn, codeDigest)
		replay = row.Stage == tokenStage
		if replay {
			// Commit revocation before reporting the protocol error.
			return closeIntents(tx, q)
		}
		record := row.Payload.V
		record.Intent.Grant.ExpiresAt = tokenExpiry
		result = record.Intent
		until := tokenExpiry
		if record.CodeUntil.After(until) {
			until = record.CodeUntil
		}
		_, err = q.Update(tx, db.Values{
			stageColumn: tokenStage, tokenColumn: tokenDigest, pruneColumn: pruneAt(until), payloadColumn: db.NewJSON(record),
		})
		return err
	})
	if err != nil {
		return Intent{}, err
	}
	if replay {
		return Intent{}, ErrInvalidGrant
	}
	return result, nil
}

// Token checks revocation and expiry on the primary connection on every use.
func (s *Store) Token(ctx context.Context, tokenDigest string, now time.Time) (Intent, error) {
	if !storeDigest.MatchString(tokenDigest) || now.IsZero() {
		return Intent{}, ErrInvalid
	}
	q := db.Table(s.table).WhereEq(tokenColumn, tokenDigest).WhereEq(stageColumn, tokenStage)
	row, err := lookupIntent(ctx, q)
	if err != nil {
		return Intent{}, err
	}
	intent := row.Payload.V.Intent
	if !now.Before(intent.Grant.ExpiresAt) {
		return Intent{}, ErrInvalidGrant
	}
	return intent, nil
}

// Revoke cancels pending prompts, unused codes and active tokens for exactly
// one application and owner at this issuer and audience.
func (s *Store) Revoke(ctx context.Context, issuer, audience string, owner panel.Principal, clientID string) error {
	if !owner.Valid() || !validLedgerStrings(issuer, audience, clientID, owner.Subject) {
		return ErrInvalid
	}
	return s.write(ctx, func(tx context.Context) error {
		q := db.Table(s.table).WhereEq(ownerColumn, ownerKey(issuer, audience, owner)).WhereEq(clientColumn, ledgerKey(clientID))
		return closeIntents(tx, q)
	})
}

// Grants lists unexpired, exchanged authorizations without handles, codes,
// token digests, PKCE challenges or redirect state.
func (s *Store) Grants(ctx context.Context, issuer, audience string, owner panel.Principal, now time.Time) ([]Grant, error) {
	return s.grants(ctx, issuer, audience, owner, now, nil)
}

func (s *Store) grants(ctx context.Context, issuer, audience string, owner panel.Principal, now time.Time,
	registered func(Intent) bool,
) ([]Grant, error) {
	if !owner.Valid() || !validLedgerStrings(issuer, audience, owner.Subject) || now.IsZero() {
		return nil, ErrInvalid
	}
	q := db.Table(s.table).WhereEq(ownerColumn, ownerKey(issuer, audience, owner)).
		WhereEq(stageColumn, tokenStage).WhereGt(pruneColumn, pruneAt(now))
	rows, err := ledgerRead(ctx, q).Select(payloadColumn).OrderBy(requestColumn).Get[db.JSON[storedIntent]](db.Writer(ctx))
	if err != nil {
		return nil, err
	}
	grants := make([]Grant, 0, len(rows))
	for _, row := range rows {
		g := row.V.Intent.Grant
		if g.Owner != owner || g.Issuer != issuer || g.Audience != audience {
			return nil, ErrInvalidGrant
		}
		if now.Before(g.ExpiresAt) && (registered == nil || registered(row.V.Intent)) {
			grants = append(grants, g)
		}
	}
	return grants, nil
}

// Prune deletes up to limit (1–1000) expired authorizations. A redeemed code
// remains available for replay detection until its own deadline even when
// the issued token has a shorter lifetime.
func (s *Store) Prune(ctx context.Context, now time.Time, limit int) (int, error) {
	if now.IsZero() || limit < 1 || limit > 1000 {
		return 0, ErrInvalid
	}
	var count int64
	err := s.write(ctx, func(tx context.Context) error {
		count = 0
		q := db.Table(s.table).WhereLe(pruneColumn, pruneAt(now))
		ids, err := q.OrderBy(pruneColumn).OrderBy(requestColumn).Limit(limit).LockForUpdate().Pluck[string](tx, requestColumn)
		if err != nil || len(ids) == 0 {
			return err
		}
		count, err = q.WhereIn(requestColumn, ids).Delete(tx)
		return err
	})
	if err != nil {
		return 0, err
	}
	return int(count), nil
}
