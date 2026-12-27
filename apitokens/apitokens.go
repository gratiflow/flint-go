// Package apitokens provides opt-in Flint panel modules for managing Laravel Go
// personal access tokens (m.Tokens = true, personal_access_tokens).
//
// Use [Module] in host-session panels to give signed-in users a personal
// Settings -> API tokens screen (and optional admin management via Config.Management).
// Use [AdminModule] in either host-session or independent-auth panels to inspect,
// revoke, and prune users' personal access tokens without issuing tokens on
// another user's behalf.
package apitokens

import (
	"go.laravel.com/auth"

	inttokens "github.com/gratiflow/flint-go/internal/modules/apitokens"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

const (
	// View permits inspecting non-secret personal access token metadata across users.
	View = inttokens.View
	// Revoke permits revoking one token or all tokens for a user.
	Revoke = inttokens.Revoke
	// Prune permits deleting expired personal access tokens older than the retention window.
	Prune = inttokens.Prune
)

// Action names an administrative operation on personal_access_tokens.
type Action = inttokens.Action

const (
	// ActionView lists and inspects non-secret token metadata.
	ActionView = inttokens.ActionView
	// ActionRevoke revokes one token or all tokens for an owner.
	ActionRevoke = inttokens.ActionRevoke
	// ActionPrune deletes expired tokens older than the configured retention age.
	ActionPrune = inttokens.ActionPrune
)

// Scope declares an allowlisted token scope selectable by users.
type Scope = inttokens.Scope

// Lifetime declares a selectable token expiration preset.
type Lifetime = inttokens.Lifetime

// Owner describes the display identity of a personal access token owner.
type Owner = inttokens.Owner

// ManagementConfig configures admin inspection, revocation and pruning of personal_access_tokens.
type ManagementConfig = inttokens.ManagementConfig

// Config configures personal self-service API tokens (and optional admin management).
type Config = inttokens.Config

// Module installs personal self-service API tokens (Settings -> API tokens) for
// host-auth panels with Laravel m.Tokens = true, plus optional admin management
// when cfg.Management is set.
func Module[U auth.Authenticatable](cfg Config) panelweb.Module {
	return inttokens.New[U](cfg)
}

// AdminModule installs only the admin management screen for personal_access_tokens
// (view, search/filter, revoke one, revoke all for user, prune expired).
// It works in both independent authentication (adminauth.Module) and host-auth panels.
func AdminModule(cfg ManagementConfig) panelweb.Module {
	return inttokens.NewAdmin(cfg)
}
