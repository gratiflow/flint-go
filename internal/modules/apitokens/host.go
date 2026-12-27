package apitokens

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/resource"
)

type hostOwner[U auth.Authenticatable] struct{ user *U }

func hostAccount[U auth.Authenticatable](r *web.Request) (owner personalOwner, err error) {
	defer func() {
		if recover() != nil {
			owner, err = nil, errors.New("flint/apitokens: self-service API tokens require auth.Session for the matching user type")
		}
	}()
	user := auth.User[U](r.Context())
	if user == nil {
		return nil, auth.ErrUnauthenticated
	}
	return hostOwner[U]{user}, nil
}

func (h hostOwner[U]) subject() string { return (*h.user).AuthIdentifier() }

func (h hostOwner[U]) configure(_ *web.Request, screen *personalScreenView) error {
	screen.CanIssue = (*h.user).AuthPassword() != ""
	if !screen.CanIssue {
		screen.UnavailableReason = localAccountRequiredText
	}
	return nil
}

func (h hostOwner[U]) tokens(ctx context.Context) (tokens []auth.PersonalAccessToken, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			tokens, err = nil, fmt.Errorf("flint/apitokens: %v", rec)
		}
	}()
	return auth.Tokens[U](ctx, h.user)
}

func (h hostOwner[U]) withConfirmation(r *web.Request, proof confirmation, apply func(context.Context) error) error {
	if (*h.user).AuthPassword() == "" {
		return inputError(localAccountRequiredText)
	}
	if err := auth.ConfirmPassword(r, proof.Current); err != nil {
		if _, ok := errors.AsType[*web.InputError](err); ok {
			return inputError("The provided password is incorrect.")
		}
		return err
	}
	return apply(r)
}

func (h hostOwner[U]) issue(
	ctx context.Context, name string, scopes []string, ttl time.Duration,
) (auth.PersonalAccessToken, string, error) {
	opts := []auth.TokenOption{auth.WithScopes(scopes...)}
	if ttl > 0 {
		opts = append(opts, auth.ExpiresIn(ttl))
	}
	created, err := auth.CreateToken[U](ctx, h.user, name, opts...)
	if err != nil {
		return auth.PersonalAccessToken{}, "", err
	}
	return created.Token, created.PlainText(), nil
}

func (h hostOwner[U]) revoke(ctx context.Context, id int64) (string, error) {
	tok, err := auth.FindToken[U](ctx, h.user, id)
	if err != nil {
		return "", err
	}
	if tok == nil {
		return "", resource.ErrNotFound
	}
	return tok.Name, tok.Revoke(ctx)
}

func (h hostOwner[U]) revokeAll(ctx context.Context) (int64, error) {
	return auth.RevokeAllTokens[U](ctx, h.user)
}
