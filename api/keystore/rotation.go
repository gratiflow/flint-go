// Package keystore adapts github.com/assurrussa/api to the host Laravel Go
// connection. It needs no panel, HTTP routes, worker or separate database.
package keystore

import (
	"context"
	"time"

	"github.com/assurrussa/api"
)

// Strategy selects when the previous secret's overlap starts.
type Strategy string

const (
	OnIssue        Strategy = "on-issue"
	OnConfirmation Strategy = "on-confirmation"
)

// Method identifies an authorized source of the confirmation. Explicit allows
// either an operator or a trusted host. The caller must authenticate the source.
type Method string

const (
	Explicit     Method = "explicit"
	Operator     Method = "operator"
	Host         Method = "host"
	FirstSuccess Method = "first-success"
)

// Fallback selects what happens when an acknowledgement is missing.
type Fallback string

const (
	Rollback Fallback = "rollback"
	Grace    Fallback = "grace"
	Custom   Fallback = "custom"
)

// Policy is snapshotted per operation. Grace extends the normal confirmation
// window. Custom reserves the extension for a host decision via Resolve.
type Policy struct {
	Strategy     Strategy      `json:"strategy"`
	Confirmation Method        `json:"confirmation"`
	Timeout      time.Duration `json:"timeout"`
	Fallback     Fallback      `json:"fallback"`
	Extension    time.Duration `json:"extension"`
}

// State is the durable outcome of a rotation. Only Waiting is mutable.
type State string

const (
	Waiting    State = "waiting"
	Confirmed  State = "confirmed"
	RolledBack State = "rolled-back"
	Revoked    State = "revoked"
)

// Rotation contains administrative metadata, never the secret or its digest.
// HardDeadline is the absolute upper bound on use of an unconfirmed version.
type Rotation struct {
	OperationID  string        `json:"operationId"`
	CredentialID string        `json:"credentialId"`
	ClientID     string        `json:"clientId"`
	VersionID    string        `json:"versionId"`
	PreviousID   string        `json:"previousId"`
	State        State         `json:"state"`
	Policy       Policy        `json:"policy"`
	Overlap      time.Duration `json:"overlap"`
	StartedAt    time.Time     `json:"startedAt"`
	Deadline     time.Time     `json:"deadline"`
	HardDeadline time.Time     `json:"hardDeadline"`
	FinishedAt   time.Time     `json:"finishedAt"`
	ConfirmedBy  Method        `json:"confirmedBy"`
}

// Decision settles a timeout. Automatic applies the declared fallback.
// Accept is reserved for a Custom callback during its bounded decision window.
// Cancel also lets a host abort a pending rotation after failed delivery.
type Decision string

const (
	Automatic Decision = "automatic"
	Accept    Decision = "accept"
	Cancel    Decision = "cancel"
)

type policyKey struct{}

// WithRotation sets the policy for api.Service.RotateOnce. Without it, the
// service's normal immediate rotation and grace period semantics apply.
func WithRotation(ctx context.Context, policy Policy) context.Context {
	return context.WithValue(ctx, policyKey{}, policy)
}

// RotationPolicy returns the requested policy, with defaults applied. Custom
// adapters can use it to persist the same policy as the built-in Store.
// The boolean distinguishes an explicit policy from an ordinary rotation.
func RotationPolicy(ctx context.Context) (Policy, bool) {
	p, ok := ctx.Value(policyKey{}).(Policy)
	return p.normalized(), ok
}

// Validate checks the policy against the requested overlap. In OnIssue mode
// the overlap must cover the whole decision window so a rollback never
// reactivates a previously retired version.
func (p Policy) Validate(overlap time.Duration) error {
	p = p.normalized()
	if p.Timeout < 0 || p.Extension < 0 || overlap < 0 || p.Timeout+p.Extension < 0 {
		return api.ErrInvalid
	}
	switch p.Confirmation {
	case Explicit, Operator, Host, FirstSuccess:
	default:
		return api.ErrInvalid
	}
	switch p.Fallback {
	case Rollback:
		if p.Extension != 0 {
			return api.ErrInvalid
		}
	case Grace, Custom:
		if p.Extension == 0 || p.Timeout == 0 {
			return api.ErrInvalid
		}
	default:
		return api.ErrInvalid
	}
	switch p.Strategy {
	case OnIssue:
		if overlap < p.Timeout+p.Extension || (p.Timeout == 0 && p.Confirmation != Explicit) {
			return api.ErrInvalid
		}
	case OnConfirmation:
		if p.Timeout == 0 {
			return api.ErrInvalid
		}
	default:
		return api.ErrInvalid
	}
	return nil
}

func (p Policy) normalized() Policy {
	if p.Strategy == "" {
		p.Strategy = OnIssue
	}
	if p.Confirmation == "" {
		p.Confirmation = Explicit
	}
	if p.Fallback == "" {
		p.Fallback = Rollback
	}
	return p
}
