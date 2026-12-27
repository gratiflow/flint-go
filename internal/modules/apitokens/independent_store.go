package apitokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/gratiflow/flint-go/internal/adminauth"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelstore"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

const (
	adminTokenTable  = "admin_tokens"
	adminTokenPrefix = "flint_admin_"
	accountColumn    = "account_id"
	versionColumn    = "security_version"
	mfaColumn        = "verified_mfa"
	digestColumn     = "digest"
	createdColumn    = "created_at"
	expiryColumn     = "expires_at"
	lastUsedColumn   = "last_used_at"
	scopeColumn      = "scopes"
)

func installAdminTokens(module *panelweb.Module) {
	module.Migrations = append(module.Migrations, db.Migration{
		Name: "2026_12_28_000001_create_flint_admin_tokens", Run: migrateAdminTokens,
	})
	panelweb.SetRequiredTables(module, map[string][]string{
		adminTokenTable: {
			"id", accountColumn, versionColumn, mfaColumn, digestColumn, metaKeyName,
			scopeColumn, createdColumn, lastUsedColumn, expiryColumn,
		},
	})
}

func migrateAdminTokens(ctx context.Context) error {
	table := panelstore.Table(ctx, adminTokenTable)
	if exists, err := schema.HasTable(ctx, table); err != nil {
		return err
	} else if !exists {
		if err := schema.Create(ctx, table, func(b *schema.Blueprint) {
			b.ID()
			b.BigInteger(accountColumn)
			b.BigInteger(versionColumn)
			b.Boolean(mfaColumn)
			b.String(digestColumn).Length(64)
			b.String(metaKeyName).Length(maxTokenNameLength)
			b.LongText(scopeColumn)
			b.BigInteger(createdColumn)
			b.BigInteger(lastUsedColumn).Nullable()
			b.BigInteger(expiryColumn)
		}); err != nil {
			return err
		}
	}
	index := panelstore.Table(ctx, "admin_token_owner")
	if exists, err := schema.HasIndex(ctx, table, index); err != nil || exists {
		return err
	}
	return schema.Alter(ctx, table, func(b *schema.Blueprint) {
		b.Index(accountColumn, "id").Name(index)
	})
}

func adminTokens(ctx context.Context) *db.Query {
	return db.Table(panelstore.Table(ctx, adminTokenTable)).On(db.From(ctx).Writer())
}

type adminTokenRow struct {
	ID, AccountID, SecurityVersion, CreatedAt, ExpiresAt int64
	LastUsedAt                                           *int64
	VerifiedMFA                                          bool
	Name, Digest                                         string
	Scopes                                               db.JSON[[]string]
}

func (row adminTokenRow) metadata() auth.PersonalAccessToken {
	tok := auth.PersonalAccessToken{
		ID: row.ID, Name: row.Name, Scopes: row.Scopes.V,
		CreatedAt: time.Unix(row.CreatedAt, 0).UTC(), ExpiresAt: new(time.Unix(row.ExpiresAt, 0).UTC()),
	}
	if row.LastUsedAt != nil {
		tok.LastUsedAt = new(time.Unix(*row.LastUsedAt, 0).UTC())
	}
	return tok
}

func adminDigest(secret string) string {
	sum := sha256.Sum256([]byte("flint/admin/token/v1\x00" + secret))
	return hex.EncodeToString(sum[:])
}

func (a independentOwner) issue(
	ctx context.Context, name string, scopes []string, ttl time.Duration,
) (auth.PersonalAccessToken, string, error) {
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	encoded := base64.RawURLEncoding.EncodeToString(secret[:])
	now := date.Now(ctx)
	row := adminTokenRow{
		Name: name, Scopes: db.NewJSON(scopes), CreatedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix(),
	}
	mfa, err := adminauth.RequiresSessionMFA(ctx, a.security, a.account.ID)
	if err != nil {
		return auth.PersonalAccessToken{}, "", err
	}
	row.ID, err = adminTokens(ctx).InsertGetID(ctx, db.Values{
		accountColumn: a.account.ID, versionColumn: a.account.SecurityVersion, mfaColumn: mfa,
		digestColumn: adminDigest(encoded), metaKeyName: row.Name, scopeColumn: row.Scopes,
		createdColumn: row.CreatedAt, expiryColumn: row.ExpiresAt,
	})
	if err != nil {
		return auth.PersonalAccessToken{}, "", err
	}
	return row.metadata(), adminTokenPrefix + strconv.FormatInt(row.ID, 10) + "." + encoded, nil
}

func (a independentOwner) tokens(ctx context.Context) ([]auth.PersonalAccessToken, error) {
	rows, err := adminTokens(ctx).WhereEq(accountColumn, a.account.ID).WhereEq(versionColumn, a.account.SecurityVersion).
		Select("id", metaKeyName, scopeColumn, createdColumn, lastUsedColumn, expiryColumn).
		OrderBy("id").Get[adminTokenRow](ctx)
	if err != nil {
		return nil, err
	}
	tokens := make([]auth.PersonalAccessToken, len(rows))
	for i, row := range rows {
		tokens[i] = row.metadata()
	}
	return tokens, nil
}

func (a independentOwner) revoke(ctx context.Context, id int64) (string, error) {
	owned := func() *db.Query {
		return adminTokens(ctx).WhereEq(accountColumn, a.account.ID).WhereEq("id", id)
	}
	token, err := owned().Select(metaKeyName).First[adminTokenRow](ctx)
	if db.IsNotFound(err) {
		return "", resource.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	count, err := owned().Delete(ctx)
	if err == nil && count == 0 {
		return "", resource.ErrNotFound
	}
	return token.Name, err
}

func (a independentOwner) revokeAll(ctx context.Context) (int64, error) {
	return adminTokens(ctx).WhereEq(accountColumn, a.account.ID).Delete(ctx)
}

// AdminVerifier selects an installation and checks the administrator's live
// admission policy. Scopes must be explicitly allowlisted by the API host.
type AdminVerifier struct {
	TablePrefix string
	Security    adminauth.Settings
	Scopes      []Scope
	Authorize   func(context.Context, panel.Principal) error
}

func adminCredential(token string) (int64, string, error) {
	body, ok := strings.CutPrefix(token, adminTokenPrefix)
	if !ok || len(body) > 19+1+43 {
		return 0, "", auth.ErrUnauthenticated
	}
	rawID, secret, _ := strings.Cut(body, ".")
	id, valid := parsePositiveDecimalID(rawID)
	if !valid || rawID != strconv.FormatInt(id, 10) || len(secret) != 43 {
		return 0, "", auth.ErrUnauthenticated
	}
	if b, err := base64.RawURLEncoding.Strict().DecodeString(secret); err != nil || len(b) != 32 {
		return 0, "", auth.ErrUnauthenticated
	}
	return id, adminDigest(secret), nil
}

func (v AdminVerifier) verifyAccount(ctx context.Context, row adminTokenRow) (panel.Principal, error) {
	account, err := adminauth.Find(ctx, row.AccountID)
	if err != nil && !db.IsNotFound(err) {
		return panel.Principal{}, err
	}
	if err != nil || account.SecurityVersion != row.SecurityVersion || account.NeedsEmail(v.Security) {
		return panel.Principal{}, auth.ErrUnauthenticated
	}
	if !row.VerifiedMFA {
		required, err := adminauth.RequiresSessionMFA(ctx, v.Security, account.ID)
		if err != nil {
			return panel.Principal{}, err
		}
		if required {
			return panel.Principal{}, auth.ErrUnauthenticated
		}
	}
	principal := panel.Principal{Namespace: panel.AdminNamespace, Subject: strconv.FormatInt(account.ID, 10)}
	return principal, v.Authorize(panel.WithPrincipal(ctx, principal), principal)
}

func (v AdminVerifier) scopes(keys []string) []string {
	return slices.DeleteFunc(keys, func(key string) bool {
		return key == "" || key == "*" || !slices.ContainsFunc(v.Scopes, func(s Scope) bool {
			return strings.TrimSpace(s.Key) == key
		})
	})
}

// VerifyAdminToken checks a raw bearer credential without a browser session.
func VerifyAdminToken(ctx context.Context, token string, v AdminVerifier) (panel.Principal, []string, error) {
	if v.Authorize == nil || len(v.Scopes) == 0 {
		return panel.Principal{}, nil, errors.New("flint/apitokens: administrator tokens require Scopes and Authorize")
	}
	if v.TablePrefix == "" {
		v.TablePrefix = panelstore.DefaultPrefix
	}
	if err := panelstore.ValidatePrefix(v.TablePrefix); err != nil {
		return panel.Principal{}, nil, err
	}
	ctx = panelstore.WithPrefix(db.Writer(ctx), v.TablePrefix)
	id, digest, err := adminCredential(token)
	if err != nil {
		return panel.Principal{}, nil, err
	}
	row, err := adminTokens(ctx).WhereEq("id", id).First[adminTokenRow](ctx)
	if err != nil && !db.IsNotFound(err) {
		return panel.Principal{}, nil, err
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(row.Digest), []byte(digest)) != 1 || row.ExpiresAt <= date.Now(ctx).Unix() {
		return panel.Principal{}, nil, auth.ErrUnauthenticated
	}
	scopes := v.scopes(row.Scopes.V)
	if len(scopes) == 0 {
		return panel.Principal{}, nil, auth.ErrUnauthenticated
	}
	principal, err := v.verifyAccount(ctx, row)
	if err != nil {
		return panel.Principal{}, nil, err
	}
	if err = row.markUsed(ctx); err != nil {
		return panel.Principal{}, nil, err
	}
	return principal, scopes, nil
}

func (row adminTokenRow) markUsed(ctx context.Context) error {
	now := date.Now(ctx).Unix()
	q := func() *db.Query {
		return adminTokens(ctx).WhereEq("id", row.ID).WhereEq(digestColumn, row.Digest).WhereGt(expiryColumn, now).
			WhereRaw("EXISTS (SELECT 1 FROM "+panelstore.Table(ctx, panelstore.AdminAccounts)+
				" WHERE id = ? AND security_version = ? AND deleted_at IS NULL)", row.AccountID, row.SecurityVersion)
	}
	count, err := q().Update(ctx, db.Values{lastUsedColumn: now})
	if err != nil || count > 0 {
		return err
	}
	// A second use in the same second need not change a row on MySQL.
	exists, err := q().Exists(ctx)
	if err == nil && !exists {
		return auth.ErrUnauthenticated
	}
	return err
}
