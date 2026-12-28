// Package delegation authorizes an application to act for a user within a
// fixed audience. An external verifier needs no built-in OAuth routes. The
// optional authorization server supports public clients using code and S256.
package delegation

import (
	"context"
	"errors"
	"time"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panel"
)

var (
	// ErrInvalid identifies an incomplete declaration or malformed request.
	ErrInvalid = errors.New("delegation: invalid configuration or input")
	// ErrInvalidGrant identifies a rejected, expired or revoked grant.
	ErrInvalidGrant = errors.New("delegation: invalid grant")
)

// Grant contains verified metadata. Epoch must change when an account is
// disabled or recreated. A credential ID is unique for one authorization.
type Grant struct {
	Issuer       string          `json:"issuer"`
	Audience     string          `json:"audience"`
	ClientID     string          `json:"clientId"`
	CredentialID string          `json:"credentialId"`
	Owner        panel.Principal `json:"owner"`
	Epoch        string          `json:"epoch"`
	Scopes       []string        `json:"scopes"`
	ExpiresAt    time.Time       `json:"expiresAt"`
}

// Provider verifies a bearer with the authority on every request. It must
// return ErrInvalidGrant for rejected tokens and report outages separately.
type Provider func(ctx context.Context, raw string) (Grant, error)

// Rights gives the current account generation and delegable scopes.
type Rights struct {
	Epoch  string
	Scopes []string
}

// Client describes a pre-registered integration. Use a new ID when ownership
// changes. The embedded issuer requires exact, registered redirect URIs.
type Client struct {
	ID           string
	Name         string
	RedirectURIs []string
	Scopes       []string
}

// Config pins the authority, audience, registered applications and the live
// account resolver. Zero lifetimes use 5 minutes, 1 minute and 1 hour.
type Config struct {
	Issuer     string
	Audience   string
	Clients    []Client
	Rights     func(context.Context, panel.Principal) (Rights, error)
	Now        func() time.Time
	ConsentTTL time.Duration
	CodeTTL    time.Duration
	TokenTTL   time.Duration
	// OnConsent can explicitly enroll the grant in managed publications
	// before releasing an authorization code to the client.
	OnConsent func(context.Context, Grant) error
}

// Intent is server-side state for one authorization request. Never pass this
// value to the browser. ExpiresAt tracks the current phase in the ledger.
type Intent struct {
	Grant        Grant  `json:"grant"`
	RedirectURI  string `json:"redirectUri"`
	State        string `json:"state"`
	Challenge    string `json:"challenge"`
	Registration string `json:"registration"`
}

// Ledger persists only digests of handles, codes and access tokens. Each
// transition is atomic. Decide with an empty code digest consumes a denial.
// Exchange on a used code invalidates its issued token and rejects replay.
type Ledger interface {
	Begin(ctx context.Context, requestDigest string, intent Intent) error
	Decide(ctx context.Context, requestDigest string, owner panel.Principal, codeDigest string,
		now, codeExpiry time.Time) (Intent, error)
	// Code preserves the original deadline. For a redeemed code retain the
	// binding while its token is active so verified replay can revoke it.
	Code(ctx context.Context, codeDigest string, now time.Time) (Intent, error)
	// RejectCode consumes a verified code and revokes any token previously
	// issued for it, even when the owner's rights can no longer be verified.
	RejectCode(ctx context.Context, codeDigest string) error
	Exchange(ctx context.Context, codeDigest, tokenDigest string, now, tokenExpiry time.Time) (Intent, error)
	Token(ctx context.Context, tokenDigest string, now time.Time) (Intent, error)
	Revoke(ctx context.Context, issuer, audience string, owner panel.Principal, clientID string) error
	Grants(ctx context.Context, issuer, audience string, owner panel.Principal, now time.Time) ([]Grant, error)
}

// Prompt describes only what a user needs to decide. Submit RequestID over
// the authenticated, CSRF-protected web route, never through a redirect.
type Prompt struct {
	RequestID string   `json:"requestId"`
	ClientID  string   `json:"clientId"`
	Name      string   `json:"name"`
	Audience  string   `json:"audience"`
	Scopes    []string `json:"scopes"`
}

// Authorization connects the host's login and optional consent renderer to
// the issuer. With a nil Render the web route returns a JSON prompt.
type Authorization struct {
	Owner  func(*web.Request) (panel.Principal, error)
	Render func(*web.Request, Prompt) *web.Response
	// Login can start a host sign-in when Owner returns api.ErrUnauthenticated.
	Login web.Handler
	// Prefix defaults to /oauth. It is independent of API and panel prefixes.
	Prefix string
}
