// Package authhub connects an independent Flint panel to an AuthHub OIDC issuer.
package authhub

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	browser "github.com/assurrussa/gossoclient"
	"go.laravel.com/db"

	"github.com/gratiflow/flint-go/adminauth"
)

const authhubCookieName = "__Host-flint-sso"

var pgSchemaName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// Config pins the authority, OIDC client and durable encryption key.
type Config struct {
	Issuer, ClientID, ClientSecret, ProjectID, StorageKey string
	ReverseProxy                                          bool
	// CAFile optionally points to a PEM CA bundle trusted when talking to the AuthHub issuer.
	CAFile string
	// Connection selects a named Laravel writer for the SDK tables. Leave empty
	// to use the current database, original migration name and browser cookie.
	Connection string
	// PostgresSchema optionally isolates gossoclient tables into a dedicated PostgreSQL schema.
	// Empty preserves the default search_path (v1.0.0-rc.1 compatible).
	PostgresSchema string
	// LogoutURL optionally redirects the browser after provider-side logout.
	LogoutURL string
}

// Provider owns the SDK client and borrows the host's writer pool.
type Provider struct {
	config       Config
	mu           sync.Mutex
	origin       string
	requireMFA   bool
	client       *browser.Client
	callbackPath string
}

var (
	_ adminauth.SSOWithCallback = (*Provider)(nil)
	_ adminauth.SSOWithLogout   = (*Provider)(nil)
)

func New(config Config) *Provider { return &Provider{config: config} }

func (p *Provider) Validate(origin string, requireMFA bool) error {
	return p.ValidateCallback(origin, adminauth.SSOCallback, requireMFA)
}

func (p *Provider) ValidateCallback(origin, callbackPath string, requireMFA bool) error {
	u, err := url.ParseRequestURI(callbackPath)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.ForceQuery ||
		!strings.HasPrefix(callbackPath, "/") || strings.HasPrefix(callbackPath, "//") ||
		u.EscapedPath() != u.Path || path.Clean(u.Path) != u.Path {
		return errors.New("flint AuthHub: invalid callback path")
	}
	issuer, err := originURL(p.config.Issuer)
	if err != nil {
		return errors.New("flint AuthHub: invalid issuer origin")
	}
	app, err := originURL(origin)
	if err != nil || strings.EqualFold(app.Hostname(), issuer.Hostname()) {
		return errors.New("flint AuthHub: APP_URL must be a distinct HTTPS origin")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(p.config.StorageKey)
	if err != nil || len(key) != 32 || p.config.ClientID == "" || p.config.ClientSecret == "" {
		return errors.New("flint AuthHub: configure client ID, secret and a base64 32-byte storage key")
	}
	if err := p.config.validateStore(); err != nil {
		return err
	}
	if strings.ContainsRune(p.config.CAFile, 0) {
		return errors.New("flint AuthHub: invalid CAFile path")
	}
	if p.config.LogoutURL != "" {
		u, err := url.Parse(p.config.LogoutURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return errors.New("flint AuthHub: LogoutURL must be an HTTPS URL")
		}
	}
	origin = strings.TrimRight(origin, "/")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.origin != "" && (p.origin != origin || p.requireMFA != requireMFA || p.callbackPath != callbackPath) {
		return errors.New("flint AuthHub: a provider is bound to one panel")
	}
	p.origin, p.requireMFA, p.callbackPath = origin, requireMFA, callbackPath
	return nil
}

func originURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") ||
		u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return nil, errors.New("invalid HTTPS origin")
	}
	return u, nil
}

func (p *Provider) FactorSettingsURL() string {
	return strings.TrimRight(p.config.Issuer, "/") + "/sso/mfa"
}

func (c Config) validateStore() error {
	if c.PostgresSchema != "" && !pgSchemaName.MatchString(c.PostgresSchema) {
		return errors.New("flint AuthHub: invalid PostgreSQL schema identifier")
	}
	if strings.TrimSpace(c.Connection) != c.Connection || strings.IndexFunc(c.Connection, unicode.IsControl) >= 0 {
		return errors.New("flint AuthHub: invalid database connection name")
	}
	return nil
}

// Keep the journal and browser binding stable across restarts and credential
// rotation. The original, including schema-only, installations keep both names.
func (c Config) storeSuffix() string {
	if c.Connection == "" {
		return ""
	}
	id := sha256.Sum256([]byte(c.Connection + "\x00" + c.PostgresSchema))
	return "_" + hex.EncodeToString(id[:])
}

func (c Config) writer(ctx context.Context) (writer *db.DB, err error) {
	if err := c.validateStore(); err != nil {
		return nil, err
	}
	// db.Connection panics without an application or a configured name. Do not
	// fall back to the host session database or expose configuration details.
	defer func() {
		if recover() != nil {
			writer, err = nil, errors.New("flint AuthHub: database connection unavailable")
		}
	}()
	if c.Connection != "" {
		ctx = db.Connection(ctx, c.Connection)
	}
	writer = db.From(ctx).Writer()
	if writer.Pool() == nil {
		return nil, errors.New("flint AuthHub: database connection unavailable")
	}
	if c.Connection != "" && c.PostgresSchema != "" && writer.Dialect() != db.Postgres {
		return nil, errors.New("flint AuthHub: named store schema requires PostgreSQL")
	}
	return writer, nil
}

// Migrations writes the SDK tables on the selected connection. The host
// migrator records completion in its own journal, possibly on another pool.
func (p *Provider) Migrations() []db.Migration {
	schemaName := p.config.PostgresSchema
	name := "2026_12_04_010009_flint_authhub_store" + p.config.storeSuffix()
	return []db.Migration{{Name: name, Run: func(ctx context.Context) error {
		writer, err := p.config.writer(ctx)
		if err != nil {
			return err
		}
		if writer.Dialect() == db.Postgres && schemaName != "" {
			return migratePostgresSchema(ctx, writer, schemaName)
		}
		ddl, err := dialectDDL(writer.Dialect())
		if err != nil {
			return err
		}
		return execDDLStatements(ddl, func(stmt string) error {
			_, execErr := writer.Exec(ctx, stmt)
			return execErr
		})
	}}}
}

func migratePostgresSchema(ctx context.Context, writer *db.DB, schemaName string) error {
	if !pgSchemaName.MatchString(schemaName) {
		return errors.New("flint AuthHub: invalid PostgreSQL schema identifier")
	}
	return db.Transaction(writer.Context(ctx), func(tx context.Context) error {
		searchPath, err := db.SelectOne[string](tx, "SHOW search_path")
		if err != nil {
			return errors.New("flint AuthHub: cannot read PostgreSQL search path")
		}
		if _, err := db.Exec(tx, `CREATE SCHEMA IF NOT EXISTS "`+schemaName+`"`); err != nil {
			return errors.New("flint AuthHub: cannot create PostgreSQL schema")
		}
		if _, err := db.Exec(tx, `SET LOCAL search_path TO "`+schemaName+`"`); err != nil {
			return errors.New("flint AuthHub: cannot select PostgreSQL schema")
		}
		if err := execDDLStatements(browser.Schema(), func(stmt string) error {
			_, execErr := db.Exec(tx, stmt)
			return execErr
		}); err != nil {
			return err
		}
		// SET LOCAL survives a released savepoint. The migrator still has to
		// record this migration in the host's journal before it commits.
		if _, err := db.SelectOne[string](tx, "SELECT pg_catalog.set_config('search_path', ?, true)", searchPath); err != nil {
			return errors.New("flint AuthHub: cannot restore PostgreSQL search path")
		}
		return nil
	})
}

func dialectDDL(dialect db.Dialect) (string, error) {
	switch dialect {
	case db.Postgres:
		return browser.Schema(), nil
	case db.SQLite:
		return browser.SQLiteSchema(), nil
	case db.MySQL:
		return browser.MySQLSchema(), nil
	default:
		return "", errors.New("flint AuthHub: requires PostgreSQL, SQLite or MySQL")
	}
}

func execDDLStatements(ddl string, execFn func(string) error) error {
	for statement := range strings.SplitSeq(ddl, ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if err := execFn(statement); err != nil {
			return errors.New("flint AuthHub: cannot migrate OIDC store")
		}
	}
	return nil
}

func (p *Provider) Ready(ctx context.Context) error { _, err := p.runtime(ctx); return err }

func (p *Provider) runtime(ctx context.Context) (*browser.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		return p.client, nil
	}
	if p.origin == "" {
		return nil, adminauth.ErrSSOUnavailable
	}
	writer, err := p.config.writer(ctx)
	if err != nil {
		return nil, adminauth.ErrSSOUnavailable
	}
	pool := writer.Pool()
	if pool.Stats().MaxOpenConnections == 1 {
		return nil, errors.New("flint AuthHub: at least two database connections are required")
	}
	var store browser.Store
	switch writer.Dialect() {
	case db.Postgres:
		if p.config.PostgresSchema != "" {
			store, err = browser.NewPostgresStoreWithSchema(ctx, pool, p.config.PostgresSchema)
		} else {
			store, err = browser.NewPostgresStore(ctx, pool)
		}
	case db.SQLite:
		store, err = browser.NewSQLiteStore(ctx, pool)
	case db.MySQL:
		store, err = browser.NewMySQLStore(ctx, pool)
	default:
		return nil, adminauth.ErrSSOUnavailable
	}
	if err != nil {
		return nil, adminauth.ErrSSOUnavailable
	}
	key, _ := base64.StdEncoding.Strict().DecodeString(p.config.StorageKey)
	options := []browser.Option{
		browser.WithIssuer(strings.TrimRight(p.config.Issuer, "/")), browser.WithOrigin(p.origin),
		browser.WithClientID(p.config.ClientID), browser.WithClientSecret(p.config.ClientSecret),
		browser.WithStorageKey(key), browser.WithStore(store), browser.WithCookieName(authhubCookieName + p.config.storeSuffix()),
		browser.WithCallback(p.origin + p.callbackPath),
	}
	if p.config.CAFile != "" {
		options = append(options, browser.WithIssuerCAFile(p.config.CAFile))
	}
	if p.config.ProjectID == "" {
		options = append(options, browser.WithAuthHubClientBoundProject())
	} else {
		options = append(options, browser.WithProjectID(p.config.ProjectID))
	}
	if p.config.ReverseProxy {
		options = append(options, browser.WithHTTPSReverseProxy())
	}
	if p.requireMFA {
		options = append(options, browser.WithRequiredAMR("mfa"))
	}
	client, err := browser.NewWithOptions(ctx, options...)
	if err != nil {
		return nil, adminauth.ErrSSOUnavailable
	}
	p.client = client
	return client, nil
}

func (p *Provider) Prepare(w http.ResponseWriter, r *http.Request) string {
	c, err := p.runtime(r.Context())
	if err != nil {
		http.Error(w, "AuthHub unavailable", http.StatusServiceUnavailable)
		return ""
	}
	if r.Context().Err() != nil {
		return ""
	}
	var csrf string
	ctx, cancel := verificationContext(r.Context())
	defer cancel()
	c.Handler(func(_ http.ResponseWriter, _ *http.Request, v browser.View) { csrf = v.CSRF }).
		ServeHTTP(w, withPath(r.WithContext(ctx), "/"))
	return csrf
}

func (p *Provider) Begin(w http.ResponseWriter, r *http.Request, fresh bool) {
	c, err := p.runtime(r.Context())
	if err != nil {
		http.Error(w, "AuthHub unavailable", http.StatusServiceUnavailable)
		return
	}
	r = withPath(r, "/login")
	if fresh {
		c.BeginReauthentication(w, r)
	} else {
		c.Begin(w, r)
	}
}

func withPath(r *http.Request, path string) *http.Request {
	r = r.Clone(r.Context())
	r.URL.Path, r.URL.RawPath = path, ""
	return r
}

func (p *Provider) Callback(w http.ResponseWriter, r *http.Request) (adminauth.SSOProof, error) {
	c, err := p.runtime(r.Context())
	if err != nil {
		http.Error(w, "AuthHub unavailable", http.StatusServiceUnavailable)
		return adminauth.SSOProof{}, err
	}
	outcome, err := c.CallbackResult(w, r)
	if err != nil {
		return adminauth.SSOProof{}, mapError(err)
	}
	proof := toFlint(outcome.Proof())
	proof.ReturnPath, proof.Transient = outcome.ReturnPath(), outcome
	return proof, nil
}

func (p *Provider) Verify(r *http.Request) (adminauth.SSOProof, error) {
	if r.Context().Err() != nil {
		return adminauth.SSOProof{}, adminauth.ErrSSOUnavailable
	}
	c, err := p.runtime(r.Context())
	if err != nil {
		return adminauth.SSOProof{}, err
	}
	ctx, cancel := verificationContext(r.Context())
	defer cancel()
	proof, err := c.Verify(r.WithContext(ctx))
	if r.Context().Err() != nil {
		return adminauth.SSOProof{}, adminauth.ErrSSOUnavailable
	}
	return toFlint(proof), mapError(err)
}

// Verify and the SDK's sign-in form preparation can both claim a rotating
// refresh token. Allow that one exchange to finish if a tab disappears.
// Keep the SDK's 12s bound and any earlier host deadline. The caller still
// uses the original request for admission, session writes and dispatch.
func verificationContext(parent context.Context) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(12 * time.Second)
	if d, ok := parent.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return context.WithDeadline(context.WithoutCancel(parent), deadline)
}

// Check validates the exact previously verified proof without refreshing it.
func (p *Provider) Check(ctx context.Context, proof adminauth.SSOProof) error {
	c, err := p.runtime(ctx)
	if err != nil {
		return err
	}
	var binding browser.Binding
	if json.Unmarshal([]byte(proof.Binding), &binding) != nil {
		return browser.ErrDenied
	}
	deadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	checked, err := c.Check(deadline, binding)
	if err != nil {
		return mapError(err)
	}
	f := toFlint(checked)
	if f.Issuer != proof.Issuer || f.Subject != proof.Subject || f.Login != proof.Login {
		return browser.ErrDenied
	}
	return nil
}

func (p *Provider) Discard(ctx context.Context, proof adminauth.SSOProof) error {
	c, err := p.runtime(ctx)
	if err != nil {
		return err
	}
	outcome, ok := proof.Transient.(browser.CallbackOutcome)
	if !ok {
		return errors.New("flint AuthHub: discard requires a callback result")
	}
	return mapError(c.DiscardCallback(ctx, outcome))
}

// SupportsProviderLogout reports that AuthHub can revoke the provider session binding.
func (*Provider) SupportsProviderLogout() bool { return true }

// Logout clears the local AuthHub browser cookie and, when remote is true,
// revokes the exact stored binding at AuthHub and returns any configured LogoutURL.
func (p *Provider) Logout(
	ctx context.Context, w http.ResponseWriter, _ *http.Request, proof adminauth.SSOProof, remote bool,
) (string, error) {
	http.SetCookie(w, &http.Cookie{
		Name: authhubCookieName + p.config.storeSuffix(), Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	if !remote {
		return "", nil
	}
	if proof.Binding != "" {
		var binding browser.Binding
		if json.Unmarshal([]byte(proof.Binding), &binding) == nil {
			if c, err := p.runtime(ctx); err == nil {
				_ = c.RevokeBinding(ctx, binding)
			}
		}
	}
	return p.config.LogoutURL, nil
}

func toFlint(value browser.Proof) adminauth.SSOProof {
	id, binding := value.Identity(), value.Binding()
	key := sha256.Sum256([]byte(binding.Reference + ":" + strconv.FormatInt(binding.LoginGeneration, 10)))
	mfa := false
	for _, v := range id.AMR {
		mfa = mfa || v == "mfa"
	}
	encoded, err := json.Marshal(binding)
	if err != nil {
		return adminauth.SSOProof{}
	}
	return adminauth.SSOProof{
		Issuer: id.Issuer, Subject: id.Subject, Login: hex.EncodeToString(key[:]),
		MFA: mfa, Binding: string(encoded), Deadline: value.Deadline(),
	}
}

func mapError(err error) error {
	switch {
	case errors.Is(err, browser.ErrRequiredAMR):
		return adminauth.ErrSSOMFA
	case errors.Is(err, browser.ErrUnavailable):
		return adminauth.ErrSSOUnavailable
	default:
		return err
	}
}
