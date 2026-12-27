// Package adminauth exposes Flint's optional independent administrator authentication,
// MFA, SSO, invitation recovery, and guest view helpers.
package adminauth

import (
	"errors"
	"slices"

	"go.laravel.com/web"

	intadminauth "github.com/gratiflow/flint-go/internal/adminauth"
	modadminauth "github.com/gratiflow/flint-go/internal/modules/adminauth"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/sociallogin"
)

// ModuleID is the stable module identifier for independent administrator authentication.
const ModuleID = "flint.independent-auth"

const (
	// EmailVerificationOff disables email verification for independent accounts.
	EmailVerificationOff = intadminauth.EmailOff
	// EmailVerificationNew requires email verification for newly created accounts.
	EmailVerificationNew = intadminauth.EmailNew
	// EmailVerificationRequired requires email verification for all independent accounts.
	EmailVerificationRequired = intadminauth.EmailRequired
	// MFAOff disables second-factor authentication.
	MFAOff = modadminauth.MFAOff
	// MFAOptional allows administrators to enroll in MFA.
	MFAOptional = modadminauth.MFAOptional
	// MFARequired requires MFA for password sign-in.
	MFARequired = modadminauth.MFARequired
	// SSOCallback is the default SSO callback path under the panel BasePath.
	SSOCallback = modadminauth.AdminSSOCallback
	// InvitationsRecover permits recovering a missing native workflow for a persisted invitation.
	InvitationsRecover = modadminauth.AdminInvitationsRecover
	// SignInPasswordAndSSO allows both local password login and configured SSO providers (default).
	SignInPasswordAndSSO = modadminauth.SignInPasswordAndSSO
	// SignInSSOOnly disables local password sign-in, password recovery, and non-SSO sessions.
	SignInSSOOnly = modadminauth.SignInSSOOnly
	// LogoutLocal signs out of the Flint panel session only (default).
	LogoutLocal = modadminauth.LogoutLocal
	// LogoutProvider signs out of Flint and initiates provider-side SSO logout when supported.
	LogoutProvider = modadminauth.LogoutProvider
	// LogoutChoice lets the administrator choose between local-only and provider-wide sign-out.
	LogoutChoice = modadminauth.LogoutChoice
	// HashBcrypt produces standard $2y$ bcrypt password hashes.
	HashBcrypt = intadminauth.HashBcrypt
	// HashArgon2id produces standard PHC $argon2id$v=19$... password hashes.
	HashArgon2id = intadminauth.HashArgon2id
)

var (
	// ErrSSOMFA indicates the SSO provider response lacked required MFA assurance.
	ErrSSOMFA = modadminauth.ErrSSOMFA
	// ErrSSOUnavailable indicates the SSO identity provider is temporarily unavailable.
	ErrSSOUnavailable = modadminauth.ErrSSOUnavailable
)

type (
	// Service exposes independent authentication lifecycle, mail outbox, SSO and realtime session helpers.
	Service = modadminauth.FacadeService
	// Config configures Flint's separate administrator accounts, browser sessions, MFA, optional SSO,
	// invitations and default profile.
	Config = modadminauth.Options
	// SecurityConfig configures optional security features of independent authentication.
	SecurityConfig = modadminauth.AdminSecurityConfig
	// MFAPolicy defines when independent password sign-in needs a second factor.
	MFAPolicy = modadminauth.MFAPolicy
	// EmailVerificationPolicy controls email verification requirements for independent accounts.
	EmailVerificationPolicy = intadminauth.EmailPolicy
	// SSO is the explicit browser identity integration for independent authentication.
	SSO = modadminauth.SSOProvider
	// SSOProvider names one adapter in Config.Providers.
	SSOProvider = modadminauth.Provider
	// SSOWithCallback is supported by providers that can move their browser callback route.
	SSOWithCallback = modadminauth.SSOWithCallback
	// SSOWithLogout is supported by providers that clear cookies or revoke provider sessions on sign-out.
	SSOWithLogout = modadminauth.SSOWithLogout
	// SignInMode controls whether local password sign-in is enabled alongside SSO.
	SignInMode = modadminauth.SignInMode
	// LogoutMode controls whether sign-out ends only the Flint session or also the SSO provider session.
	LogoutMode = modadminauth.LogoutMode
	// SSOIdentity pins an exact external identity (provider, issuer, subject) for initial owner setup.
	SSOIdentity = modadminauth.SSOIdentity
	// SSOProof contains verified identity and the provider session ownership fence.
	SSOProof = modadminauth.SSOProof
	// SocialProvider selects a Laravel Social driver for independent sign-in.
	SocialProvider = sociallogin.Provider
	// RealtimeSession is an observation of a server-side Flint session.
	RealtimeSession = modadminauth.RealtimeSession
	// HashAlgorithm selects the target password hashing algorithm for NewPasswordHasher.
	HashAlgorithm = intadminauth.HashAlgorithm
	// PasswordHasher hashes, verifies, and checks rehash eligibility for independent admin accounts.
	PasswordHasher = intadminauth.PasswordHasher
	// PasswordHasherConfig configures Flint's optional multi-algorithm bcrypt/Argon2id hasher.
	PasswordHasherConfig = intadminauth.PasswordHasherConfig
)

// NewPasswordHasher validates cfg and constructs an opt-in multi-algorithm hasher
// supporting bcrypt ($2a$/$2b$/$2y$) and PHC Argon2id ($argon2id$v=19$...) with
// automatic algorithm detection and transparent rehash upgrades on login.
func NewPasswordHasher(cfg PasswordHasherConfig) (PasswordHasher, error) {
	return intadminauth.NewPasswordHasher(cfg)
}

// PasswordHasherFromEnv constructs an opt-in multi-algorithm PasswordHasher from
// process environment variables (FLINT_PASSWORD_HASH=bcrypt|argon2id and optional
// FLINT_BCRYPT_ROUNDS / FLINT_ARGON2_* tuning variables).
func PasswordHasherFromEnv() (PasswordHasher, error) {
	return intadminauth.PasswordHasherFromEnv()
}

// PasswordHasherFromLookup constructs an opt-in multi-algorithm PasswordHasher using getenv.
func PasswordHasherFromLookup(getenv func(string) string) (PasswordHasher, error) {
	return intadminauth.PasswordHasherFromLookup(getenv)
}

// Module enables Flint's own administrator accounts and a separate browser session
// scoped under the panel's BasePath.
func Module(cfg ...Config) panelweb.Module {
	var settings Config
	var err error
	if len(cfg) > 1 {
		err = errors.New("flint: expected at most one adminauth.Config")
	} else if len(cfg) == 1 {
		settings = cfg[0]
		settings.SocialProviders = slices.Clone(settings.SocialProviders)
		settings.Providers = slices.Clone(settings.Providers)
		if settings.Profile != nil {
			copied := *settings.Profile
			copied.Fields = slices.Clone(copied.Fields)
			settings.Profile = &copied
		}
	}
	module := panelweb.Module{ID: ModuleID}
	panelweb.SetModuleFeature(&module, modadminauth.Feature{Config: settings, Err: err})
	return module
}

// GuestView applies Flint's public brand and guest preferences to a host-owned form.
func GuestView(r *web.Request, tablePrefix, name string, data any) *web.Response {
	return modadminauth.GuestAuthView(r, tablePrefix, name, data)
}
