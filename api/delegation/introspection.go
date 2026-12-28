package delegation

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gratiflow/flint-go/internal/panel"
)

// IntrospectionConfig connects an RFC 7662 access-token endpoint. ClientID and
// ClientSecret authenticate Flint to the issuer, independently of the apps in
// Config.Clients. The endpoint must reject refresh tokens and other token kinds.
// A custom Transport must verify TLS. Zero Timeout defaults to five seconds.
type IntrospectionConfig struct {
	Endpoint     string
	ClientID     string
	ClientSecret string
	Issuer       string
	Audience     string
	Transport    http.RoundTripper
	Timeout      time.Duration
	Now          func() time.Time // Use the same clock as Config.Now. Defaults to time.Now.
	Resolve      func(ctx context.Context, claims IntrospectionClaims) (IntrospectionIdentity, error)
}

// IntrospectionClaims carries issuer-verified identifiers and extension fields.
// Treat the subject as local to its issuer.
type IntrospectionClaims struct {
	Issuer   string                    `json:"iss"`
	Subject  string                    `json:"sub"`
	ClientID string                    `json:"client_id"` //nolint:tagliatelle // RFC 7662.
	TokenID  string                    `json:"jti"`
	Extra    map[string]jsontext.Value `json:",embed"`
}

// IntrospectionIdentity binds claims to a local account and its epoch at grant
// time, never the current epoch. A blank CredentialID uses the issuer's jti.
// Return ErrInvalidGrant from Resolve for unknown or ineligible subjects.
type IntrospectionIdentity struct {
	Owner        panel.Principal
	Epoch        string
	CredentialID string
}

type introspectionResponse struct {
	IntrospectionClaims
	Active    *bool          `json:"active"`
	Audience  jsontext.Value `json:"aud"`
	TokenType string         `json:"token_type"` //nolint:tagliatelle // RFC 7662.
	Scope     string         `json:"scope"`
	ExpiresAt int64          `json:"exp"`
	NotBefore int64          `json:"nbf"`
}

var (
	introspectionBearer = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)
	errIntrospection    = errors.New("delegation: introspection unavailable")
)

// NewIntrospection returns a live Provider for active Bearer responses carrying
// iss, sub, client_id, aud, scope and exp. The host maps identity using Resolve.
// Use a custom Provider for other authentication methods or response profiles.
func NewIntrospection(cfg IntrospectionConfig) (Provider, error) {
	if !validIssuer(cfg.Endpoint) || !validIssuer(cfg.Issuer) || !identifier(cfg.Audience) ||
		!identifier(cfg.ClientID) || !identifier(cfg.ClientSecret) || cfg.Timeout < 0 || cfg.Resolve == nil {
		return nil, ErrInvalid
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	client := &http.Client{
		Transport: cfg.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(ctx context.Context, token string) (Grant, error) {
		if len(token) > 8192 || !introspectionBearer.MatchString(token) {
			return Grant{}, ErrInvalidGrant
		}
		ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
		defer cancel()
		if err := ctx.Err(); err != nil {
			return Grant{}, err
		}
		response, err := cfg.request(ctx, client, token)
		if canceled := ctx.Err(); canceled != nil {
			return Grant{}, canceled
		}
		if err != nil {
			return Grant{}, err
		}
		return cfg.grant(ctx, response)
	}, nil
}

func (cfg IntrospectionConfig) request(
	ctx context.Context, client *http.Client, token string,
) (introspectionResponse, error) {
	form := url.Values{"token": {token}, "token_type_hint": {"access_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return introspectionResponse{}, errIntrospection
	}
	req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(req)
	if err != nil {
		return introspectionResponse{}, errIntrospection
	}
	defer response.Body.Close()
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK || len(response.Header.Values("Content-Type")) != 1 ||
		err != nil || media != "application/json" {
		return introspectionResponse{}, errIntrospection
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	var result introspectionResponse
	if err != nil || len(body) > limit || json.Unmarshal(body, &result) != nil || result.Active == nil {
		return introspectionResponse{}, errIntrospection
	}
	return result, nil
}

func (cfg IntrospectionConfig) grant(ctx context.Context, result introspectionResponse) (Grant, error) {
	now := cfg.Now().Unix()
	scopes := strings.Split(result.Scope, " ")
	if !*result.Active || !strings.EqualFold(result.TokenType, "Bearer") ||
		result.Issuer != cfg.Issuer || !hasAudience(result.Audience, cfg.Audience) ||
		!identifier(result.Subject) || !clientName.MatchString(result.ClientID) || !scopesValid(scopes) ||
		result.ExpiresAt <= now || result.NotBefore > now {
		return Grant{}, ErrInvalidGrant
	}
	identity, err := cfg.Resolve(ctx, result.IntrospectionClaims)
	if canceled := ctx.Err(); canceled != nil {
		return Grant{}, canceled
	}
	if err != nil && !errors.Is(err, ErrInvalidGrant) {
		return Grant{}, errIntrospection
	}
	if identity.CredentialID == "" {
		identity.CredentialID = result.TokenID
	}
	if err != nil || !identity.Owner.Valid() || !identifier(identity.Epoch) || !identifier(identity.CredentialID) {
		return Grant{}, ErrInvalidGrant
	}
	return Grant{
		Issuer: result.Issuer, Audience: cfg.Audience, ClientID: result.ClientID,
		CredentialID: identity.CredentialID, Owner: identity.Owner, Epoch: identity.Epoch,
		Scopes: scopes, ExpiresAt: time.Unix(result.ExpiresAt, 0).UTC(),
	}, nil
}

func hasAudience(value jsontext.Value, audience string) bool {
	if value.Kind() == '"' {
		var one string
		return json.Unmarshal(value, &one) == nil && one == audience
	}
	var many []string
	return json.Unmarshal(value, &many) == nil && slices.Contains(many, audience) &&
		!slices.ContainsFunc(many, func(s string) bool { return !identifier(s) })
}
