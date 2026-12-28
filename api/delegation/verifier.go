package delegation

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/resource"
)

// Verifier checks the token, its issuer and audience, the registered client
// and the current owner's permissions. It never installs HTTP routes.
type Verifier struct {
	cfg     Config
	clients map[string]Client
	verify  Provider
}

var (
	scopeName  = regexp.MustCompile(`^[\x21\x23-\x5B\x5D-\x7E]{1,128}$`)
	clientName = regexp.MustCompile(`^[a-zA-Z0-9._~-]{1,128}$`)
)

// NewVerifier uses a host provider, for example an introspection client.
// Register Authenticate on the relevant publications only.
func NewVerifier(cfg Config, verify Provider) (*Verifier, error) {
	if verify == nil || cfg.Rights == nil || !validIssuer(cfg.Issuer) || !identifier(cfg.Audience) || len(cfg.Clients) == 0 {
		return nil, ErrInvalid
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	v := &Verifier{cfg: cfg, clients: make(map[string]Client, len(cfg.Clients)), verify: verify}
	for _, c := range cfg.Clients {
		if !clientName.MatchString(c.ID) || !identifier(c.Name) || !scopesValid(c.Scopes) || v.clients[c.ID].ID != "" {
			return nil, ErrInvalid
		}
		c.Scopes = slices.Clone(c.Scopes)
		c.RedirectURIs = slices.Clone(c.RedirectURIs)
		v.clients[c.ID] = c
	}
	v.cfg.Clients = nil
	return v, nil
}

func identifier(s string) bool {
	return s != "" && utf8.ValidString(s) && len(s) <= 2048 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n")
}

func validIssuer(issuer string) bool {
	u, err := url.Parse(issuer)
	return err == nil && identifier(issuer) && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(issuer, "?#\\") && u.String() == issuer
}

func scopesValid(scopes []string) bool {
	if len(scopes) == 0 || len(scopes) > 128 {
		return false
	}
	for i, s := range scopes {
		if !scopeName.MatchString(s) || slices.Contains(scopes[:i], s) {
			return false
		}
	}
	return true
}

func (v *Verifier) now() time.Time { return v.cfg.Now().UTC() }

// ClientID returns the application acting for the owner in a Resource API request.
func ClientID(ctx context.Context) string {
	id, _ := api.Current(ctx)
	return id.ApplicationID
}

// Identity returns the enrollment identity for a trusted grant. It does not
// verify credentials or read the user's rights.
func Identity(g Grant) api.Identity {
	return api.Identity{
		Principal: g.Owner, ApplicationID: g.ClientID, Scopes: slices.Clone(g.Scopes),
		CredentialID: ledgerKey(g.Issuer, g.Audience, "enroll", g.ClientID, g.Epoch, g.CredentialID),
	}
}

// Authenticate adapts live delegation checks to api.Publication.Authenticate.
// Authorize still has to require the relevant scopes for every operation.
func (v *Verifier) Authenticate(r *web.Request) (api.Identity, error) {
	raw := r.BearerToken()
	if len(r.Header.Values("Authorization")) != 1 || len(raw) > 8192 || !introspectionBearer.MatchString(raw) {
		return api.Identity{}, api.ErrUnauthenticated
	}
	grant, err := v.verify(r.Context(), raw)
	if err == nil {
		grant, err = v.current(r.Context(), grant)
	}
	if errors.Is(err, ErrInvalidGrant) {
		return api.Identity{}, api.ErrUnauthenticated
	}
	if err != nil {
		return api.Identity{}, err
	}
	return Identity(grant), nil
}

func (v *Verifier) current(ctx context.Context, g Grant) (Grant, error) {
	client, ok := v.clients[g.ClientID]
	if !ok || g.Issuer != v.cfg.Issuer || g.Audience != v.cfg.Audience || !g.Owner.Valid() || !utf8.ValidString(g.Owner.Subject) ||
		!identifier(g.CredentialID) || !identifier(g.Epoch) || !scopesValid(g.Scopes) || !v.now().Before(g.ExpiresAt) {
		return Grant{}, ErrInvalidGrant
	}
	rights, err := v.cfg.Rights(ctx, g.Owner)
	if err != nil {
		return Grant{}, err
	}
	if rights.Epoch != g.Epoch || !v.now().Before(g.ExpiresAt) {
		return Grant{}, ErrInvalidGrant
	}
	g.Scopes = effective(g.Scopes, client, rights)
	if len(g.Scopes) == 0 {
		return Grant{}, resource.ErrForbidden
	}
	return g, nil
}

func effective(scopes []string, c Client, r Rights) []string {
	return slices.DeleteFunc(slices.Clone(scopes), func(scope string) bool {
		return !slices.Contains(c.Scopes, scope) || !slices.Contains(r.Scopes, scope)
	})
}

// currentOwner resolves an authenticated browser identity independently of
// any credentials offered to the Resource API.
func currentOwner(r *web.Request, a Authorization) (panel.Principal, error) {
	owner, err := a.Owner(r)
	if err != nil {
		return panel.Principal{}, err
	}
	if !owner.Valid() {
		return panel.Principal{}, api.ErrUnauthenticated
	}
	return owner, nil
}
