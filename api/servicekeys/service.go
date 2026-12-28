// Package servicekeys connects independent machine credentials to Resource API.
// Hosts can use the Laravel Go keystore and the upstream key manager without
// installing this package, the settings screen or a job scheduler.
package servicekeys

import (
	"context"
	"errors"
	"slices"
	"time"

	keys "github.com/assurrussa/api"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/api"
	"github.com/gratiflow/flint-go/api/keystore"
	"github.com/gratiflow/flint-go/internal/panel"
)

// Store augments the upstream operation receipt contract with bounded rotation.
// Implementations must snapshot keystore.WithRotation in the same transaction.
type Store interface {
	keys.Store
	keys.OperationStore
	Now() time.Time
	Rotation(ctx context.Context, operationID string) (keystore.Rotation, error)
	RotationForVersion(ctx context.Context, versionID string) (keystore.Rotation, error)
	PendingForCredential(ctx context.Context, credentialID string) (keystore.Rotation, error)
	Pending(ctx context.Context, after string, limit int) ([]keystore.Rotation, error)
	Confirm(ctx context.Context, operationID, versionID string, method keystore.Method) (keystore.Rotation, error)
	Resolve(ctx context.Context, operationID, versionID string, decision keystore.Decision) (keystore.Rotation, error)
}

var _ Store = (*keystore.Store)(nil)

// Plan selects how long both keys can coexist and when that interval begins.
type Plan struct {
	Policy  keystore.Policy
	Overlap time.Duration
}

// Config contains the code-defined ceilings and optional host integrations.
// The keys alias refers to github.com/assurrussa/api.
type Config struct {
	Keys keys.Config
	Plan func(context.Context, keys.Credential) (Plan, error)
	// Schedule returns due jobs with stable operation IDs. Tick never generates
	// a new ID after a lost response.
	Schedule func(context.Context) ([]Job, error)
	// Deliver is the one-time destination for scheduled secrets.
	Deliver func(context.Context, keys.OperationReceipt, string) error
	// Decide can resolve a Custom timeout within the configured extension.
	Decide func(context.Context, keystore.Rotation) (keystore.Decision, error)
	// Notify receives safe metadata. Receipts and rotations remain authoritative.
	Notify func(context.Context, Event)
}

// Service uses the application's primary database on every verification.
type Service struct {
	manager *keys.Service
	store   Store
	cfg     Config
}

// New builds a strict verifier. The optional schedule needs a delivery target.
func New(store Store, cfg Config) (*Service, error) {
	if store == nil || cfg.Schedule != nil && cfg.Deliver == nil {
		return nil, keys.ErrInvalid
	}
	cfg.Keys.Scopes = slices.Clone(cfg.Keys.Scopes)
	manager, err := keys.New(store, cfg.Keys)
	if err != nil {
		return nil, err
	}
	return &Service{manager: manager, store: store, cfg: cfg}, nil
}

// Manager exposes trusted client administration, IssueOnce, Operation and
// revocation. Use Rotate to apply this service's per-client rotation plan.
func (s *Service) Manager() *keys.Service { return s.manager }

// Close releases the underlying manager.
func (s *Service) Close() error { return s.manager.Close() }

// Rotate applies the integration plan to a generation-checked operation.
// A repeated operation never returns another copy of the secret.
func (s *Service) Rotate(ctx context.Context, job Job) (keys.OperationResult, error) {
	cred, err := s.manager.Credential(ctx, job.CredentialID)
	if err != nil {
		return keys.OperationResult{}, err
	}
	plan := Plan{Policy: keystore.Policy{Strategy: keystore.OnConfirmation, Timeout: 24 * time.Hour}}
	// The original overlap is part of the immutable upstream fingerprint.
	// A deployment may have changed the policy since the first request.
	if existing, lookup := s.store.Rotation(ctx, job.OperationID); lookup == nil {
		plan = Plan{Policy: existing.Policy, Overlap: existing.Overlap}
	} else if !errors.Is(lookup, keys.ErrNotFound) {
		return keys.OperationResult{}, lookup
	} else if s.cfg.Plan != nil {
		plan, err = s.cfg.Plan(ctx, cred)
		if err != nil {
			return keys.OperationResult{}, err
		}
	}
	if err = plan.Policy.Validate(plan.Overlap); err != nil {
		return keys.OperationResult{}, err
	}
	req := keys.RotateRequest{CredentialID: cred.ID, ExpectedGeneration: job.Generation, TTL: job.TTL, GracePeriod: plan.Overlap}
	result, err := s.manager.RotateOnce(keystore.WithRotation(ctx, plan.Policy), job.OperationID, req)
	if err == nil && result.Issued != nil {
		s.emit(ctx, Event{Kind: Rotated, OperationID: job.OperationID, CredentialID: cred.ID, VersionID: result.Receipt.Version.ID})
	}
	return result, err
}

// Confirm records an acknowledgement from the trusted host.
func (s *Service) Confirm(ctx context.Context, operationID, versionID string) (keystore.Rotation, error) {
	return s.confirm(ctx, operationID, versionID, keystore.Host)
}

func (s *Service) confirm(ctx context.Context, op, version string, source keystore.Method) (keystore.Rotation, error) {
	rotation, err := s.store.Confirm(ctx, op, version, source)
	if rotation.State != keystore.Waiting && rotation.State != "" {
		s.emit(ctx, outcome(rotation))
	}
	return rotation, err
}

// Identity converts a github.com/assurrussa/api credential into a Flint API
// identity for explicit settings.Manager.Enroll. The host verifies the owner
// separately. The integration retains its grant across rotations.
func Identity(cred keys.Credential) api.Identity {
	return api.Identity{
		Principal:    panel.Principal{Namespace: api.ServiceNamespace, Subject: cred.ClientID},
		CredentialID: cred.ID, Scopes: slices.Clone(cred.Scopes),
	}
}

// Authenticate verifies a bearer and intersects the key, client and current
// code-defined scopes. Assign it to Publication.Authenticate. The publication
// still decides which operations these scopes permit.
func (s *Service) Authenticate(r *web.Request) (api.Identity, error) {
	if len(r.Header.Values("Authorization")) != 1 || r.BearerToken() == "" {
		return api.Identity{}, api.ErrUnauthenticated
	}
	verified, err := s.manager.AuthenticateDetails(r.Context(), r.BearerToken())
	if errors.Is(err, keys.ErrUnauthorized) {
		return api.Identity{}, api.ErrUnauthenticated
	}
	if err != nil {
		return api.Identity{}, err
	}
	p := verified.Principal
	id := Identity(keys.Credential{ID: p.CredentialID, ClientID: p.ClientID, Scopes: p.Scopes})
	id.Scopes = slices.DeleteFunc(id.Scopes, func(scope string) bool { return !slices.Contains(s.cfg.Keys.Scopes, scope) })
	// Generation one is issued, never rotated, even if a newer version is pending.
	if verified.Generation != 1 {
		id.AfterSuccess = func(ctx context.Context) { s.firstSuccess(ctx, verified.SecretVersionID) }
	}
	return id, nil
}

func (s *Service) firstSuccess(ctx context.Context, versionID string) {
	rotation, err := s.store.RotationForVersion(ctx, versionID)
	if errors.Is(err, keys.ErrNotFound) {
		return
	}
	if err == nil && rotation.State == keystore.Waiting && rotation.Policy.Confirmation == keystore.FirstSuccess {
		_, err = s.confirm(ctx, rotation.OperationID, versionID, keystore.FirstSuccess)
	}
	if err != nil {
		s.emit(ctx, Event{Kind: ConfirmationFailed, OperationID: rotation.OperationID, VersionID: versionID})
	}
}
