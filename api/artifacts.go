package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/resource"
)

func (ep Endpoint) privateArtifact() bool {
	switch ep.Kind {
	case JobStart, JobStatus, JobResult, ImportPreview, ImportApply:
		return true
	default:
		return false
	}
}

type freshDecisionKey struct{}

func (ep Endpoint) freshAccess() bool {
	switch ep.Kind {
	case FileUpload, FileDownload, FileDelete, Export:
		return true
	default:
		return ep.privateArtifact()
	}
}

// Visitor returns the publication-scoped guest digest for row policies.
// It is empty for authenticated callers or when GuestID was not configured.
func Visitor(ctx context.Context) string {
	state, _ := ctx.Value(requestKey{}).(requestState)
	return state.visitor
}

func withFreshDecision(ctx context.Context) context.Context {
	return context.WithValue(db.ReadFromWriter(ctx), freshDecisionKey{}, true)
}

// RequiresFreshDecision asks host authorization callbacks to bypass cached
// permissions when approving durable commands or reading private results.
func RequiresFreshDecision(ctx context.Context) bool {
	return ctx.Value(freshDecisionKey{}) != nil
}

func (e endpoint) owner(r *web.Request) (JobOwner, error) {
	if identity, ok := Current(r.Context()); ok {
		if !validRef(identity.CredentialID) || !utf8.ValidString(identity.Principal.Subject) ||
			identity.ApplicationID != "" && !validRef(identity.ApplicationID) {
			return JobOwner{}, resource.ErrForbidden
		}
		return verifiedOwner(identity), nil
	}
	guest := Visitor(r.Context())
	if guest == "" {
		return JobOwner{}, resource.ErrForbidden
	}
	return JobOwner{GuestID: guest}, nil
}

func (e endpoint) admitGuest(r *web.Request, state requestState) (context.Context, endpoint, error) {
	ctx := r.Context()
	if e.publication.GuestID == nil {
		return e.authorize(ctx)
	}
	guest, err := e.publication.GuestID(r)
	if err != nil {
		return ctx, e, err
	}
	if !validRef(guest) {
		return ctx, e, resource.ErrForbidden
	}
	state.visitor = BearerID("visitor\x00" + e.publication.Name + "\x00" + guest)
	return e.authorize(context.WithValue(ctx, requestKey{}, state))
}

func validRef(s string) bool {
	return len(s) > 0 && len(s) <= 4096 && strings.TrimSpace(s) == s && utf8.ValidString(s)
}

func verifiedOwner(identity Identity) JobOwner {
	return JobOwner{Principal: identity.Principal, CredentialID: identity.CredentialID, ApplicationID: identity.ApplicationID}
}

func (e endpoint) transferOwner(r *web.Request) (string, error) {
	owner, err := e.owner(r)
	if err != nil {
		return "", err
	}
	// Keep the import receipt binding independent of the queue's JSON schema.
	b, err := json.Marshal([]string{
		"flint.import.v1", e.publication.Name, e.publication.Resource,
		owner.Principal.Namespace, owner.Principal.Subject, owner.CredentialID, owner.ApplicationID, owner.GuestID,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(b)
	return hex.EncodeToString(digest[:]), nil
}
