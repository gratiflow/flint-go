// Package adminauth owns Flint's independent administrator authentication.
package adminauth

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panelstore"
)

const (
	maxEmailBytes = 254
	// SSOFreshAtKey stores the unix timestamp of the most recent fresh=true SSO
	// authentication in the administrator's server-side session.
	SSOFreshAtKey = "flint.admin.sso_fresh_at"
	// SSOOnlyFreshWindow bounds how long a fresh SSO authentication authorizes
	// sensitive actions such as issuing MCP keys or linking a second SSO provider.
	SSOOnlyFreshWindow = 5 * time.Minute
)

// Account is an administrator in Flint's own catalog.
type Account struct {
	ID              int64
	Email           string
	DisplayName     string
	SecurityVersion int64
	EmailRequired   bool
	VerifiedEmail   string
}

func (a Account) sameSecurityState(other Account) bool {
	return a.ID == other.ID && a.Email == other.Email && a.SecurityVersion == other.SecurityVersion
}

type credentials struct {
	ID              int64
	Email           string
	PasswordHash    string
	DisplayName     string
	SecurityVersion int64
	EmailRequired   bool
	VerifiedEmail   string
}

// Find loads a current administrator from the writer connection.
func Find(ctx context.Context, id int64) (Account, error) {
	return db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).On(db.From(ctx).Writer()).
		Select("id", "email", "display_name", "security_version", emailRequiredField, verifiedEmailField).
		WhereNull("deleted_at").WhereEq("id", id).First[Account](ctx)
}

// Authenticate verifies a valid email and password against Flint's own catalog.
func Authenticate(ctx context.Context, email, password string) (Account, bool, error) {
	hasher := PasswordHasherFrom(ctx)
	maxVerify := hasher.MaxPasswordBytes()
	if hasCustomPasswordHasher(ctx) && maxVerify < maxAuthPasswordBytes {
		maxVerify = maxAuthPasswordBytes
	}
	email, valid := canonicalEmail(email)
	if !valid || password == "" || len(password) > maxVerify {
		return Account{}, false, nil
	}

	record, err := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).On(db.From(ctx).Writer()).
		Select("id", "email", "password_hash", "display_name", "security_version", emailRequiredField, verifiedEmailField).
		WhereNull("deleted_at").WhereEq("email", email).First[credentials](ctx)
	if err != nil && !db.IsNotFound(err) {
		return Account{}, false, fmt.Errorf("flint: load administrator credentials: %w", err)
	}

	// Some database collations match different spellings. Authenticate only
	// against the exact canonical address and give other matches dummy hash work.
	// Accounts provisioned for SSO-only have an empty password hash and can never
	// authenticate with a password.
	if record.Email != email || record.PasswordHash == "" {
		record = credentials{}
	}
	if !hasher.CheckLogin(ctx, password, record.PasswordHash) {
		return Account{}, false, nil
	}

	if hasher.NeedsRehash(ctx, record.PasswordHash) && len(password) <= hasher.MaxPasswordBytes() {
		digest, err := hasher.Make(ctx, password)
		if err != nil {
			return Account{}, false, err
		}
		written, err := replacePasswordHash(ctx, record, digest)
		if err != nil || !written {
			return Account{}, false, err
		}
	}

	return Account{
		EmailRequired: record.EmailRequired, VerifiedEmail: record.VerifiedEmail,
		ID: record.ID, Email: record.Email, DisplayName: record.DisplayName, SecurityVersion: record.SecurityVersion,
	}, true, nil
}

// A cost upgrade never changes the security version or revives a deleted
// account. A concurrent credential write wins and requires a fresh attempt.
func replacePasswordHash(ctx context.Context, record credentials, digest string) (bool, error) {
	n, err := securityTableQuery(ctx, panelstore.AdminAccounts).
		WhereEq("id", record.ID).WhereNull("deleted_at").
		WhereEq("security_version", record.SecurityVersion).
		WhereEq(accountPasswordHashField, record.PasswordHash).
		Update(ctx, db.Values{accountPasswordHashField: digest})
	return n == 1, err
}

func canonicalEmail(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if len(email) > maxEmailBytes {
		return "", false
	}
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return "", false
	}

	return email, true
}

var ProfileMigration = db.Migration{Name: "2026_12_05_010030_flint_admin_display_name", Run: func(ctx context.Context) error {
	table := panelstore.Table(ctx, panelstore.AdminAccounts)
	if exists, err := schema.HasColumn(ctx, table, "display_name"); err != nil || exists {
		return err
	}
	return schema.Alter(ctx, table, func(b *schema.Blueprint) {
		b.String("display_name").Length(120).Default("")
	})
}}

// HasPassword reports whether the active administrator has a local password hash.
func HasPassword(ctx context.Context, id int64) (bool, error) {
	row, err := db.Table(panelstore.Table(ctx, panelstore.AdminAccounts)).On(db.From(ctx).Writer()).
		Select("password_hash").WhereNull("deleted_at").WhereEq("id", id).First[struct {
		PasswordHash string
	}](ctx)
	if err != nil {
		return false, err
	}
	return row.PasswordHash != "", nil
}

// UseSSOConfirmation selects fresh SSO for passwordless accounts and strict SSO panels.
func UseSSOConfirmation(ctx context.Context, id int64, ssoOnly bool) (bool, error) {
	password, err := HasPassword(ctx, id)
	return ssoOnly || !password, err
}

// AuthorizeFreshSSO verifies that the session holds a recent fresh=true SSO
// authentication stamp within SSOOnlyFreshWindow.
func AuthorizeFreshSSO(ctx context.Context, freshAt int64) error {
	if freshAt <= 0 {
		return ErrInvalid
	}
	now := date.Now(ctx).Unix()
	if now < freshAt || now-freshAt > int64(SSOOnlyFreshWindow.Seconds()) {
		return ErrExpired
	}
	return nil
}

// SSOConfirmation carries only the provider evidence needed for a protected action.
type SSOConfirmation struct {
	Provider string
	Social   bool
	MFA      bool
	FreshAt  int64 `json:"-"`
}

// SessionSSO reads the server-side binding validated by the login middleware.
func SessionSSO(r *web.Request) SSOConfirmation {
	proof, ok := r.Session().Value[SSOConfirmation](SSOSessionKey)
	if !ok || proof.Provider == "" {
		return SSOConfirmation{}
	}
	proof.FreshAt, _ = r.Session().Value[int64](SSOFreshAtKey)
	return proof
}

type confirmedFactorKey struct{}

// ConfirmedMFA reports whether this protected action verified a second factor
// for the given account. Enrollment alone is insufficient evidence.
func ConfirmedMFA(ctx context.Context, accountID int64) bool {
	id, ok := ctx.Value(confirmedFactorKey{}).(int64)
	return ok && id > 0 && id == accountID
}

func withConfirmedFactor(ctx context.Context, accountID int64, verified bool) context.Context {
	if !verified {
		accountID = 0
	}
	return context.WithValue(ctx, confirmedFactorKey{}, accountID)
}

// WithFreshAccountSSO runs a protected mutation serialized with the access
// catalog and account lock after fresh SSO re-authentication has been verified.
func WithFreshAccountSSO(
	ctx context.Context, a Account, proof SSOConfirmation, lockAccess, apply func(context.Context) error,
) error {
	if err := AuthorizeFreshSSO(ctx, proof.FreshAt); err != nil {
		return err
	}
	return protectedUpdate(ctx, a, lockAccess, func(tx context.Context) error {
		return apply(withConfirmedFactor(tx, a.ID, proof.MFA))
	})
}

func UpdateDisplayName(ctx context.Context, account Account, name string) error {
	if account.DisplayName == name {
		return nil
	}
	count, err := securityTableQuery(ctx, panelstore.AdminAccounts).
		WhereEq("id", account.ID).WhereEq("security_version", account.SecurityVersion).WhereEq("display_name", account.DisplayName).
		Update(ctx, db.Values{"display_name": name})
	if err == nil && count != 1 {
		return ErrInvalid
	}
	return err
}
