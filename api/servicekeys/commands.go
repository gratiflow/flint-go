package servicekeys

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	rotateAction = "rotate"
	expireAction = "expire"
)

type command struct {
	Action      string   `json:"action"`
	ClientID    string   `json:"clientId"`
	KeyID       string   `json:"keyId"`
	VersionID   string   `json:"versionId"`
	OperationID string   `json:"operationId"`
	Name        string   `json:"name"`
	Scopes      []string `json:"scopes"`
	Days        int      `json:"days"`
	Generation  int64    `json:"generation"`
}

type reply struct {
	Token    string `json:"token,omitempty"`
	Replayed bool   `json:"replayed,omitempty"`
}

func commandResponse(result reply) *web.Response {
	return web.JSON(result).
		WithHeader("Cache-Control", "private, no-store").
		WithHeader("Referrer-Policy", "no-referrer")
}

func failure(err error) *web.Response {
	code := http.StatusServiceUnavailable
	switch {
	case errors.Is(err, keys.ErrInvalid):
		code = http.StatusUnprocessableEntity
	case errors.Is(err, keys.ErrConflict), errors.Is(err, keys.ErrNotFound):
		code = http.StatusConflict
	case errors.Is(err, keys.ErrForbidden), errors.Is(err, keys.ErrUnauthorized):
		code = http.StatusForbidden
	}
	return commandResponse(reply{}).WithStatus(code)
}

func (h screen) submit(r *web.Request) *web.Response {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Header.Get("X-Inertia") != "" || r.Body == nil {
		return failure(keys.ErrInvalid)
	}
	in, bad := panelweb.ReadJSON[command](r)
	if bad != nil {
		return failure(keys.ErrInvalid)
	}
	result, err := h.service.execute(r.Context(), in)
	if err != nil {
		return failure(err)
	}
	return commandResponse(result)
}

func (s *Service) execute(ctx context.Context, in command) (reply, error) {
	switch in.Action {
	case "create":
		_, err := s.manager.CreateClient(ctx, strings.TrimSpace(in.Name), in.Scopes)
		return reply{}, err
	case "scopes":
		return reply{}, s.manager.SetClientScopes(ctx, in.ClientID, in.Scopes)
	case "disable", "enable":
		return reply{}, s.manager.SetClientBanned(ctx, in.ClientID, in.Action == "disable")
	case "revokeAll":
		return reply{}, s.manager.RevokeAll(ctx, in.ClientID)
	case "issue":
		return s.issue(ctx, in)
	case "confirm", expireAction, rotateAction, "revoke":
		return s.keyCommand(ctx, in)
	default:
		return reply{}, keys.ErrInvalid
	}
}

func (s *Service) keyCommand(ctx context.Context, in command) (reply, error) {
	key, err := s.manager.Credential(ctx, in.KeyID)
	if err != nil {
		return reply{}, err
	}
	if key.ClientID != in.ClientID {
		return reply{}, keys.ErrConflict
	}
	switch in.Action {
	case "confirm", expireAction:
		r, lookup := s.store.Rotation(ctx, in.OperationID)
		if lookup != nil {
			return reply{}, lookup
		}
		if r.CredentialID != key.ID || r.ClientID != key.ClientID {
			return reply{}, keys.ErrConflict
		}
		if in.Action == expireAction {
			if r.VersionID != in.VersionID || s.store.Now().Before(r.HardDeadline) {
				return reply{}, keys.ErrConflict
			}
			return reply{}, s.settle(ctx, r)
		}
		_, err = s.confirm(ctx, r.OperationID, in.VersionID, keystore.Operator)
		return reply{}, err
	case rotateAction:
		return s.issue(ctx, in)
	default:
		return reply{}, s.manager.Revoke(ctx, key.ID)
	}
}

func (s *Service) issue(ctx context.Context, in command) (reply, error) {
	actor, ok := panel.PrincipalFrom(ctx)
	if !ok || !actor.Valid() {
		return reply{}, keys.ErrForbidden
	}
	if in.Days < 1 || in.Days > int(s.cfg.Keys.MaxTTL/day) || in.OperationID == "" || len(in.OperationID) > 128 {
		return reply{}, keys.ErrInvalid
	}
	// Scope the browser's idempotency key to its authenticated operator. The
	// stored operation ID, as returned in the pending row, is used for approval.
	id := api.BearerID("service-operation\x00" + panel.PreferenceKey(actor) + "\x00" + in.OperationID)
	ttl := time.Duration(in.Days) * day
	var result keys.OperationResult
	var err error
	if in.Action == rotateAction {
		result, err = s.Rotate(ctx, Job{OperationID: id, CredentialID: in.KeyID, Generation: in.Generation, TTL: ttl})
	} else {
		result, err = s.manager.IssueOnce(ctx, id, keys.IssueRequest{
			ClientID: in.ClientID, Name: strings.TrimSpace(in.Name), Scopes: in.Scopes, TTL: ttl,
		})
	}
	if err != nil {
		return reply{}, err
	}
	if result.Issued == nil {
		return reply{Replayed: true}, nil
	}
	return reply{Token: result.Issued.Token}, nil
}
