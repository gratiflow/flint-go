package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/panel"
)

// LaravelToken accepts only a personal access token verified by Laravel's
// API guard. A browser session or a custom guard never qualifies as a token.
func LaravelToken(r *web.Request) (Identity, error) {
	ctx := r.Context()
	token := auth.CurrentToken(ctx)
	if token == nil || auth.ID(ctx) == "" {
		return Identity{}, ErrUnauthenticated
	}
	return Identity{
		Principal: panel.Principal{Namespace: panel.LaravelNamespace, Subject: auth.ID(ctx)},
		Scopes:    token.Scopes, CredentialID: BearerID(r.BearerToken()),
	}, nil
}

// Bearer adapts a host or independent administrator verifier. The verifier
// checks the account and returns its currently granted scopes on each request.
func Bearer(verify func(context.Context, string) (panel.Principal, []string, error)) func(*web.Request) (Identity, error) {
	return func(r *web.Request) (Identity, error) {
		token := r.BearerToken()
		if verify == nil || token == "" || len(r.Header.Values("Authorization")) != 1 {
			return Identity{}, ErrUnauthenticated
		}
		principal, scopes, err := verify(r.Context(), token)
		if err != nil {
			return Identity{}, err
		}
		return Identity{Principal: principal, Scopes: scopes, CredentialID: BearerID(token)}, nil
	}
}

// BearerID identifies a high-entropy credential for enrollment. Never accept
// this identifier as proof of authentication or expose it in a public response.
func BearerID(raw string) string {
	if raw == "" {
		return ""
	}
	digest := sha256.Sum256([]byte("flint.api.bearer.v1\x00" + raw))
	return hex.EncodeToString(digest[:])
}
