package delegation

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	authCode        = "code"
	accessDenied    = "access_denied"
	invalidGrant    = "invalid_grant"
	invalidRequest  = "invalid_request"
	clientParam     = "client_id"
	redirectParam   = "redirect_uri"
	challengeMethod = "S256"
	scopeParam      = "scope"
	tokenPurpose    = "token"
)

// Server is the optional authorization-code issuer. Only Routes mounts
// endpoints. An API-only process can use Authenticate with the same ledger.
type Server struct {
	v      *Verifier
	ledger Ledger
}

// NewServer accepts public clients with exact redirect URIs. Use an HTTPS
// origin for the issuer and for callbacks other than native IP loopback.
func NewServer(cfg Config, ledger Ledger) (*Server, error) {
	if ledger == nil {
		return nil, ErrInvalid
	}
	if cfg.ConsentTTL == 0 {
		cfg.ConsentTTL = 5 * time.Minute
	}
	if cfg.CodeTTL == 0 {
		cfg.CodeTTL = time.Minute
	}
	if cfg.TokenTTL == 0 {
		cfg.TokenTTL = time.Hour
	}
	if cfg.ConsentTTL < time.Second || cfg.CodeTTL < time.Second || cfg.CodeTTL > 10*time.Minute || cfg.TokenTTL < time.Second {
		return nil, ErrInvalid
	}
	s := &Server{ledger: ledger}
	v, err := NewVerifier(cfg, s.lookup)
	if err != nil {
		return nil, err
	}
	for _, c := range v.clients {
		if len(c.RedirectURIs) == 0 {
			return nil, ErrInvalid
		}
		for i, raw := range c.RedirectURIs {
			if !validRedirect(raw) || slices.Contains(c.RedirectURIs[:i], raw) {
				return nil, ErrInvalid
			}
		}
	}
	s.v = v
	return s, nil
}

func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !identifier(raw) || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") ||
		u.User != nil || u.String() != raw ||
		strings.ContainsAny(raw, "#\\") {
		return false
	}
	if u.Scheme != "https" {
		ip, parseErr := netip.ParseAddr(u.Hostname())
		if u.Scheme != "http" || parseErr != nil || !ip.IsLoopback() {
			return false
		}
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for _, k := range []string{authCode, "state", "iss", "error", "error_description", "error_uri"} {
		if q.Has(k) {
			return false
		}
	}
	return true
}

// Authenticate verifies delegated tokens without installing the issuer.
func (s *Server) Authenticate(r *web.Request) (api.Identity, error) { return s.v.Authenticate(r) }

func (s *Server) lookup(ctx context.Context, raw string) (Grant, error) {
	if !opaque(raw) {
		return Grant{}, ErrInvalidGrant
	}
	in, err := s.ledger.Token(ctx, s.key(tokenPurpose, raw), s.v.now())
	if err != nil {
		return Grant{}, err
	}
	if !s.registered(in) {
		return Grant{}, ErrInvalidGrant
	}
	return in.Grant, nil
}

// Revoke disconnects one application including outstanding prompts and
// unredeemed codes. The host must authorize the owner before calling it.
func (s *Server) Revoke(ctx context.Context, owner panel.Principal, clientID string) error {
	if !owner.Valid() || !clientName.MatchString(clientID) {
		return ErrInvalid
	}
	return s.ledger.Revoke(ctx, s.v.cfg.Issuer, s.v.cfg.Audience, owner, clientID)
}

// Routes adds browser consent, account connections and revocation under
// the host web stack, plus a stateless token endpoint in the bare stack.
func (s *Server) Routes(a Authorization) laravel.Package { return &routes{s, a} }

type routes struct {
	*Server
	options Authorization
}

func (h *routes) Register(app *laravel.Registrar) error {
	p := h.options.Prefix
	if p == "" {
		p = "/oauth"
	}
	if h.Server == nil || h.options.Owner == nil || !panelweb.ValidBasePath(p) || p == "/" {
		return ErrInvalid
	}
	app.Web(func(r *routing.Router, _ *config.Config) {
		r.Get(p+"/authorize", h.withOwner(h.requestConsent))
		r.Post(p+"/authorize", h.withOwner(h.decide))
		r.Get(p+"/connections", h.withOwner(h.connections))
		r.Post(p+"/revoke", h.withOwner(h.revoke))
	})
	app.Bare(func(r *routing.Router, _ *config.Config) { r.Post(p+"/token", h.exchange) })
	return nil
}

func (s *Server) key(kind, raw string) string {
	return ledgerKey(s.v.cfg.Issuer, s.v.cfg.Audience, kind, raw)
}

func (s *Server) registered(in Intent) bool {
	c, ok := s.v.clients[in.Grant.ClientID]
	return ok && in.Grant.Issuer == s.v.cfg.Issuer && in.Grant.Audience == s.v.cfg.Audience &&
		in.Registration == registration(c) && slices.Contains(c.RedirectURIs, in.RedirectURI)
}

func registration(c Client) string {
	return ledgerKey(c.ID, c.Name, strings.Join(c.RedirectURIs, "\n"))
}

func secret() string {
	var data [32]byte
	_, _ = rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

func opaque(s string) bool {
	if len(s) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 32
}
