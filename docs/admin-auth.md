# Independent administrator authentication

Install `adminauth.Module(...)` to give Flint its own accounts and
server-side sessions. Configure `IndependentAuthConfig.Security` for MFA, recovery and outgoing
mail. Applications that use their own login continue to supply their
existing identity and access policies. See the [React starter](../examples/starter/README.md)
for the Dokploy configuration and exact environment variables.

## Set up the first administrator

For a [fresh Laravel Go project](installation.md#new-project-without-a-site-login)
register `adminauth.Module()` and use `panel.Run(bootstrap.Options())`.
Run these commands in the host application.

```sh
go run . migrate
go run . flint:admin:create owner@example.test
go run . serve
```

Enter the password twice in the terminal. Open `/admin/login`, or
`/office/login` for a panel with `BasePath: "/office"`. The site keeps its
own login. Use the first account to manage access after enabling the
built-in Access module and running its migrations.

Apply the panel migrations before serving requests. On an unused database,
`FIRST_ADMIN_SETUP_TOKEN` in the starter enables the setup form at
`/admin/auth/register`. The host supplies the token to `adminauth.Config.FirstAdminSetupToken`.
Use a random 32-byte hex token and remove it after setup. The same one-time
operation also runs on the first `flint:admin:create EMAIL`. Account creation,
system superuser status and the setup fence commit together.

An upgrade with existing accounts closes web setup. The CLI can create
additional accounts without granting the superuser role. If the account catalog
becomes empty after setup, `flint:admin:create EMAIL` restores an owner. Use
`flint:admin:owner EMAIL` to appoint an existing account.

With built-in Flint Access, superusers get the Flint-managed rights of existing
and newly registered resources. Host admission and delegated business policies
still apply. The built-in catalog preserves at least one active owner through
supported access mutations. With a custom `Access.Source`, the host supplies
grants and owner status for `flint-admin` identities through that source.
[Access policies](access.md)

## Optional password hashing (bcrypt and Argon2id)

By default (`adminauth.Config.PasswordHasher == nil`), independent accounts use
Laravel Go's native `go.laravel.com/hash` (`$2y$` bcrypt with `BCRYPT_ROUNDS`).

When migrating existing `$argon2id$` or bcrypt password hashes without forcing
password resets, or when selecting Argon2id for new accounts (`v1.0.0-rc.2+`),
attach an explicit `PasswordHasher`:

```go
hasher, err := adminauth.PasswordHasherFromEnv() // FLINT_PASSWORD_HASH=bcrypt|argon2id
if err != nil {
    return err
}
login := adminauth.Module(adminauth.Config{
    PasswordHasher: hasher,
})
```

- Both `$2a$`/`$2b$`/`$2y$` bcrypt and PHC `$argon2id$v=19$m=...,t=...,p=...`
  hashes are auto-detected and verified on sign-in.
- After a successful sign-in, Flint transparently rehashes the stored digest
  to the configured target algorithm (`bcrypt` or `argon2id`) and parameters
  without bumping `security_version` or dropping active sessions.
- Removing `PasswordHasher` switches cleanly back to Laravel Go's native
  `go.laravel.com/hash` driver.

## Protect and recover an account

Choose the second-factor policy for panel accounts, then decide how a
user who loses their device can recover access.

### Verify the current administrator email

Set `AdminSecurityConfig.EmailVerification` or the starter's
`FLINT_EMAIL_VERIFICATION`. This applies to independent accounts only.

| Value | Before entering the panel |
| --- | --- |
| `off` (default) | No first-login code. Existing verification and enrollment records survive. |
| `new` | Require a code for an unverified account created under `new` or `required`. |
| `required` | Require a code for every unverified address, including the owner. |

Migrate with verification off and upgrade **all** processes that can create
administrators first. Test delivery through the [auth mail worker](#configure-mail-and-server-services)
and check the owner's mailbox and CLI recovery access before enabling a
requirement. Startup rejects an enabled requirement without a mail transport.
Switching back to off temporarily leaves both columns intact. Existing
accounts and accounts created while off have no creation requirement.
Restoring a trashed account preserves both fields.

A password, SSO or social login that still needs verification leads to
`/auth/verify-email` under the panel prefix. Request a code, then enter it
on the same [verification screen](verify-email-mobile-vue.png). When the
first sign-in also requires MFA setup, verify the address before enrolling
a factor. Administrators who already have a factor must pass that challenge
first. A resend replaces the previous code subject to the delivery limit.
Neither the pending session nor old unverified sessions authorize panel
or realtime access under the active requirement. Successful
verification invalidates earlier sessions. A valid accepted invitation
proves the destination in the account creation transaction. Sending a
message alone proves nothing. A change of address always requires its own
code and only the replacement address is verified on success.

### Require two-factor authentication for independent sign-in

Set the MFA policy when registering `adminauth.Module` in the host
bootstrap. With an existing security configuration, change just its
`MFA` field to preserve mail, recovery and expiry settings.

```go
login := adminauth.Module(adminauth.Config{
    Security: adminauth.SecurityConfig{MFA: adminauth.MFARequired},
})
panel := flint.New(cfg, flint.Shell(login)...)
```

Start with the [independent application](installation.md#new-project-without-a-site-login).
Try a password, then request a protected page before finishing TOTP
setup. Access should remain pending. Complete the challenge and check
the page again. A site using its own Laravel Go session login can
install [`flint.TwoFactor[U]`](host-application.md#host-session-two-factor-authentication)
and `flint.TwoFactorChallenge[U]` instead of `adminauth.Module`:

| Mode | Module | Backing store | Features |
| --- | --- | --- | --- |
| Independent admin auth | `adminauth.Module(...)` | `flint_admin_factors` + hashed `flint_admin_codes` | TOTP + email OTP, `MFAOptional` / `MFARequired`, owner recovery, SSO |
| Host session auth | `flint.TwoFactor[U](...)` | Encrypted `users.two_factor` (`go.laravel.com/auth`) | TOTP + 8 recovery codes, optional `Required: true` panel gate, `flint.TwoFactorChallenge[U]` |

The two modes are mutually exclusive per panel; combining them fails closed at startup.

Install `apitokens.IndependentModule` for administrators who need to issue
their own [personal tokens](resource-api.md). Choose finite lifetimes and explicit
scopes. The module stores only verification material and metadata. A change
of account security version invalidates the previous credentials.

Independent panels can still inspect, revoke and prune host users' Laravel Go
`personal_access_tokens` without mixing session models by installing
`apitokens.AdminModule(...)` (or `flint.WithAPITokenManagement(...)` in presets);
see [Personal access tokens (`apitokens`)](host-application.md#personal-access-tokens-apitokens).

The policies are `off` (default), `optional` and `required`. TOTP and saved
one-use recovery codes work without mail. The host may explicitly allow a
six-digit email code, including in required mode. When the same mailbox
handles sign-in verification and password reset, both depend on control of
that mailbox.

In required mode, password verification creates a five-minute pending
session. This session can enroll or prove a factor but has no administrator
authority. Successful verification issues a new administrator session. For
a realtime channel, use `Panel.Auth().SessionMiddleware` under
`/admin`, then bind `Auth().RealtimeIdentity` and
`Auth().ReadRealtimeSession` to the realtime adapter. Preserve the
session expiry and observation times. The realtime module's existing
access and lease policies still apply.

The browser retries a form submission once after Flint confirms that CSRF
rejected the original request before the action ran and the submitting session
is still active. Native forms use a network-only service worker under `/admin/`
where the browser allows it. If Flint requires a new sign-in, it returns to the
original panel document, including supported filters and an anchor, after
checking permission to view it. A fresh sign-in requires a new submission.

The security screen is available through the account menu. It handles
password, email and factor changes. The new email takes effect after its
one-time code is confirmed. Flint notifies the former address and ends old
sessions. A password reset or `flint:admin:password EMAIL` also ends old
sessions while retaining enrolled factors. The CLI asks for the new
password interactively. Repeating a password reset request keeps the current
link usable until it expires. A confirmed local delivery failure allows a new
request to replace that link. The link and manual code are two ways to use the
same one-time proof. It expires 60 minutes after the request by default.
Set `AdminSecurityConfig.PasswordResetMinutes` to change the lifetime for
newly issued proofs. Automatic reset links carry the token in a browser
fragment and submit it with the password form.

If all factors are lost, set an account-specific recovery token and open
`/admin/auth/recover`. The existing factors stay active until the replacement
TOTP has been confirmed. At commit Flint revokes the old factors and sessions
and permanently consumes that token. Keep the newly issued recovery codes.

### Lost phone and recovery codes

On the second-factor challenge, choose **I lost my phone** and enter one
saved recovery code. In **Security**, choose **Replace verification method**.
Confirm your password. For five minutes after a recovery-code login, the same
session can replace the factor or regenerate codes without spending a second
code. This also works with the last code and with a local second factor
after Laravel Social sign-in. If the panel requires email verification,
finish it first. Other actions keep their own checks.

Confirm the new authenticator before discarding the old one. Cancelling,
letting setup expire or entering a wrong code leaves the old factor active.
With two or fewer unused codes, select **Regenerate recovery codes** and
store the new set when shown. Regeneration retires the previous set and
invalidates sessions and tokens tied to the old security version. The
configured mail service can notify the owner after the change commits.
The message contains no codes or setup key.

### Login and verification limits

| Entry point | Scope and limit | When to retry |
| --- | --- | --- |
| Host password, `auth.Attempt` | Five checks per minute per normalized login and IP network | One slot every 12 seconds. A matching password clears the counter even when a second factor is pending. |
| Host second factor | Five attempts per minute per account and purpose, separate for login and setup | One slot every 12 seconds. A login challenge lasts ten minutes. |
| Independent sign-in and factor | Eight POSTs per minute per IP network on **each** route, including factor changes from an independent session | One slot every 7.5 seconds per route. A pending code is an accepted password in the audit log. |
| Independent factor challenge | Five failed checks per challenge, valid for five minutes | The fifth failure ends the challenge with HTTP 422. After expiry, return to sign-in or restart setup in Security. |
| Independent email codes | Wait 60 seconds between sends for the same challenge. Up to three sends per challenge and three per recipient per five minutes | If the send limit is reached, wait for a new window. A refused resend leaves the current code usable until it expires. |

Route throttling returns HTTP 429 with a `Retry-After` delay in seconds.
The separate mail delivery limit returns HTTP 429 without this header.
Loading the form does not spend a POST attempt.

### Confirm sensitive actions

A host can require [recent confirmation](host-application.md#require-recent-confirmation)
for selected routes. Open **Settings → Confirm your identity** and use your
password and any required second factor. A qualifying SSO login must still
be fresh. A social login alone does not count. Confirming again cannot
extend the provider's window. Confirmation belongs to one account, session
and security version. After confirmation, return to the action and submit
it again. The action still requires its usual permissions.

## Profile, brand and saved sign-in

Independent administrators can edit their display name in Profile. Account
settings contain the verified email change and linked identities. Security settings
contain the password and authenticator controls available to the current session.

### Add fields to the current user's profile

Declare a `profile.Editor` to edit host-owned, single-line text fields
on the stock React and Vue page at `<panel base>/settings/profile`. The
application owns its table, migration, validation and write logic. Flint
uses the verified session principal and accepts no account ID from the form.

```go
editor := &profile.Editor{
    Fields: profile.FieldsFromForm(
        form.Text("patronymic", "Patronymic"),
        form.Text("job_title", "Job title").Hint("Shown in internal directory."),
    ),
    Load: loadDetails, Validate: validateDetails, Save: saveDetails,
}
panel := flint.New(flint.Config{ClientFS: flintreact.FS()},
    adminauth.Module(adminauth.Config{Profile: editor}),
    flint.Settings(),
)
```

`profile.FieldsFromForm(...)` and `profile.SectionFromForm(...)` reuse
the standard `form.*` fluent builders directly; explicit `[]profile.Field`
structs (including per-locale `Labels`) remain supported as well.

For independent accounts Flint prepends the display name. It keeps an
unset name empty even when the menu displays the email as a fallback.
Once set, the name cannot be cleared. The additional fields and the name
commit together when `Save` uses the supplied transaction context on the
panel database. A separate connection cannot join that transaction.

For host login, set `Editor: editor` on your existing
`profile.Options` in `profile.Module(...)`. The host owns the transaction.
Declare a field with key `name` if users can change their display name and
return the saved name from `Identity`. Without an editor the host profile
remains read-only. Do not combine `Editor` with `UpdateName` or
`IndependentAuthConfig.Profile` with a replacement profile module.

Custom clients should submit a native HTML form to `profileForm.url` with
`method="post"`, the session CSRF token and URL-encoded fields. The editor
needs the full HTML page to display validation errors. It returns HTTP 400
before calling `Validate` or `Save` for requests that prefer JSON, exclude
HTML or send `X-Requested-With: XMLHttpRequest`, `X-Inertia` or `X-Flint-Form`.
The editor also checks the form's `_token` against the current session on
same-origin submissions. A missing or stale token stops the write before
validation, so a tab left open through a sign-in change cannot save its
draft under the new account. Reload the profile before submitting again.

- Key storage by both `Principal.Namespace` and `Principal.Subject`. Panel
  admission still applies to every visit and submission.
- `Load` returns a map of field keys to values. The server only projects
  declared fields into the profile form, including when redisplaying an
  invalid draft. Keep sensitive credentials out of this form.
- `Validate` may normalize submitted values in place without changing
  their keys. Return safe field messages in the first result, using
  `flint.ActionLocale(ctx)` for the current language. Return infrastructure
  failures as errors. Validation failures redisplay the draft with HTTP 422.
- `Save` receives the submitted keys only. Preserve omitted values, clear
  optional values submitted as empty strings and return whether anything
  changed. A successful change triggers a notification after commit.

See the [Starter callbacks](../examples/starter/bootstrap/profile_editor.go)
for both login modes and the [database test](../examples/starter/profile_editor_test.go)
for partial updates, clearing and disabling the editor. Rebuild custom clients with the matching SDK before
enabling the editor. Use keyed Go literals for `Config` and `ProfileOptions`.

The Starter shows the same fields in [React on desktop](starter-profile-editor-react.png)
and [Vue on mobile](starter-profile-editor-vue.png).

### Branding and saved sign-in

The project appearance module supplies the public brand for login and the panel.
A holder of `AppearanceUpdate` can edit its name, colors and light and dark
logos. Logos accept PNG and WebP up to 1 MiB and 1024 × 1024 pixels and are
served as PNG from revisioned URLs. The host serves the application favicon at
`/favicon.ico`.

Ordinary local sign-in has a browser-session cookie, a two-hour inactivity
limit and a 24-hour absolute limit. Selecting **Remember me** after successful
local sign-in keeps the session for up to seven days by default. Configure this
with `AdminSecurityConfig.RememberDuration`. Required MFA completes before Flint
issues a persistent cookie. Background reads and realtime keepalives do not
extend inactivity. Sessions from before the upgrade retain the remaining time
up to their last activity plus two hours. AuthHub owns its own token rotation
and central session lifetime.

In the independent panel, browser Back/Forward and a restored browser
document request a fresh page from the server. This prevents an open tab
from restoring a previous session's panel data after sign-in changes in
another tab. If you cancel the warning about unsaved appearance changes,
the current page and its address are restored without discarding the draft.
Continuing discards the draft and requests the selected page from the server.
Ordinary Inertia links inside the panel and the host site's own navigation
are unchanged.

## Configure mail and server services

Apply migrations before serving. With independent authentication,
`panel.Run(options)` checks each configured SSO provider and starts one mail
worker for the HTTP server. A host that calls `app.Serve` directly can wrap it
in [`panel.RunServerRuntime`](modules-and-slots.md#optional-server-services) for the same
lifecycle. Both paths wait for the worker on shutdown. Use
`panel.Auth().MailReady()` in readiness when mail is enabled.

Only a host that owns each service individually needs to call
`panel.Auth().ReadySSO(app.Context(ctx))` at startup and run one of
`panel.Auth().RunMail` (with a transport) or `panel.Auth().RunMailCleanup` (without
one). Pass the server's Laravel context, cancel it on shutdown and wait for
the worker before closing the app. Skip these manual steps with either
managed path above.

CLI and HTTP changes write their
notification with the account transaction. The worker sends it after
commit. The outbox uses the application key and supports Laravel's
previous application keys while they are configured. In the Compose starter,
set `APP_PREVIOUS_KEYS` to the comma-separated previous keys. Keep a previous
key available while persisted factors or pending mail still use it.
Delivered and expired messages retain only delivery metadata in the active
outbox. With mail disabled, the worker only clears expired payloads.
Cleanup resumes when the application restarts. Backups and
prior database log records follow the database's retention policy. Operations
requiring email are unavailable while mail is disabled.

Pass `authmail.Laravel("smtp")`, `authmail.Laravel("resend")`,
`authmail.Laravel("ses")`, `authmail.SMTP(cfg)` / `authmail.SMTPFromEnv(env)`,
`authmail.FromConfig(smtpTransport)` (binding `MAIL_FROM_ADDRESS` /
`MAIL_FROM_NAME` from Laravel config to an explicit non-logging `mail.Transport`,
such as SMTP or local Mailpit), or `authmail.Transport(from, smtpTransport)`
(explicit sender address + non-logging `mail.Transport`) to
`adminauth.SecurityConfig.Mail`. `authmail.Laravel("smtp")` binds
`MAIL_HOST`, `MAIL_PORT`, `MAIL_USERNAME`, `MAIL_PASSWORD` and
`MAIL_ENCRYPTION` (`tls` on 465, `starttls` on 587, or plain for local Mailpit)
automatically through `authmail.NewSMTPTransport`. Network errors and `4xx`
SMTP responses before `DATA` retry via `authmail.ErrRetry`; only mid-transfer
disconnects after `DATA` return `authmail.ErrUnknown`. Logging transports
(`mail.LogTransport`) are rejected so secret codes never reach application logs. When `Auth().RunMail` starts, Flint uses
the application's Laravel configuration to prepare the built-in transport
and sender address. It bypasses the mailer registry, so a host override
under the same name cannot redirect codes into a log. The worker reuses
the transport across deliveries and creates a fresh message with its own
deadline and stable delivery ID for each attempt. Preparing a transport
sends no mail.

Use a bare `MAIL_FROM_ADDRESS` and supply `RESEND_API_KEY` for Resend.
A configuration error here stops the worker before it claims a message.
SES can use the standard AWS credential chain. Restart the application
with the new configuration after changing sender settings. To supply
a custom sender, pass a ready `authmail.Sender` directly.

For NotifyHub, configure `notifyhub.AuthMail` from `github.com/gratiflow/flint-go/integrations/notifyhub` with a gateway accepting
`POST /v1/notifications`. Set `NOTIFYHUB_URL` to the gateway origin or its
deployment prefix, such as `https://notify.example/prefix`. Flint appends the
endpoint path. Flint gives security messages that contain secrets
high priority and passes their original expiry. NotifyHub encrypts pending
bodies. A successful queue receipt transfers delivery ownership to NotifyHub.
Flint clears the encrypted body and retains NotifyHub's `receipt_id` alongside
the local delivery and operation IDs. Use the receipt ID to look up the
notification in NotifyHub. Acceptance by the mail provider and receipt in the
inbox have separate checks.

Choose the length of new email codes with `AdminSecurityConfig.EmailDigits`
(6 by default or 8). Authenticator apps continue to use six-digit TOTP. Flint allows three sends per
challenge and recipient within five minutes, with at least 60 seconds between
sends for an active challenge.
The separate [host confirmation API](admin-invitations-and-profiles.md) is also available without
independent administrator accounts.

Flint renders security emails with Laravel Go Mail before it commits the encrypted
outbox entry. Rendering does not send or queue a Laravel email. Choosing
`notifyhub.AuthMail`, `authmail.Laravel("resend")`, or
`authmail.Laravel("ses")` changes delivery, not the template or auth flow.
NotifyHub needs its own sender and project credentials, not `MAIL_FROM_ADDRESS`.
Never use the general-purpose log mailer for real one-time codes.

To use standard Laravel package views, override individual files in the
application's registered views (normally `resources/views`), for example:

- `vendor/flint-auth-mail/ru/code/subject.txt` (single-line subject)
- `vendor/flint-auth-mail/ru/code/body.html` (escaped HTML)
- `vendor/flint-auth-mail/ru/code/body.txt` (plain text)

Flint’s built-in authentication emails use the native Laravel mail layout in
both locales. Invitation and password reset emails use Laravel’s action
button. Their plain-text alternatives are unchanged.
Use the same structure for `en` and for the message kinds below. Laravel's
package-view override wins over the fallback files; changes apply to new
deliveries only. Queued items and retries keep their original rendered content,
delivery ID, expiry and gateway receipt semantics.

For existing applications, the project can still pass an `fs.FS` in `AdminSecurityConfig.Templates`. Put
overrides at paths such as `ru/code/subject.tmpl` or
`en/password_reset/html.tmpl`. Each of `code`, `password_reset`,
`email_change_requested` and `security_changed` has a subject, plain-text
and HTML template. The project can override individual files. Render data
includes `.Brand`, the available display `.Name`, and fields relevant to the
message, such as `.Code`, `.Purpose`, `.Link` or `.Change`. Reset templates
also receive `.ManualLink` for the manual entry form and `.ValidMinutes`
for the lifetime. Flint preflights the packaged files and `Templates` overrides in both
languages during registration. Laravel applies its normal view validation to
application-owned `vendor/` overrides; exercise those with a test render for
each language when installing them. The outbox stores the final rendered
content encrypted.

## Sign in with Laravel Social

Enable drivers separately in each application. Set the starter's
`FLINT_SOCIAL_PROVIDERS=google,github,microsoft` or the example site's
`SITE_SOCIAL_PROVIDERS` to a comma-separated subset. Both default to empty.
Configure Laravel's client ID and secret for each driver, for example
`GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET`. Choose `MICROSOFT_TENANT`
for Microsoft. Google Analytics grants are independent. Register these
callback paths at the trusted application origin set by `APP_URL`.

| Application | Example callback |
| --- | --- |
| [Site example](../testdata/first-login/host/social.go) | `/staff/social/github/callback` |
| Independent panel | `/admin/auth/social/github/callback` or `/office/auth/social/github/callback` |
| Existing named SSO | `/office/auth/sso/work/callback` |

For the [Laravel Go social drivers](https://laravel.com/go/docs/social-login),
the panel uses the current web request's isolated Laravel session. A second
attempt for the same driver replaces the first, including a link attempt.
The callback must arrive within five minutes. The original SSO adapters
keep their separate multi-tab flow and the `default` key.

On the site, provision the example's `social_accounts` table with a primary
key `id`, `user_id`, `source`, `subject` and `require_mfa`. Enforce a unique
pair of source and subject. The executable [site fixture](../testdata/first-login/host/social_test.go)
shows how to get the source from the selected provider's Settings and
store the stable subject. Site policy decides MFA before Laravel login.
Flint then checks the [staff model](authorization.md#admit-employees-from-the-host).
For site passwords and current-address verification, see
[the native site routes](../testdata/first-login/host/recovery.go) and
[User methods](../testdata/first-login/models/mail.go). Configure the site's
queue, mail and shared cache. The independent password reset uses a separate
database proof even if both accounts have the same numeric identifier.

The [independent sign-in screen](social-login-react.png) shows each enabled
provider alongside the password form. To link an account, sign in with a
password and open the account settings. Confirm your identity and choose
**Link**. Matching email addresses never create accounts, establish links
or grant access. GitHub can withhold the address. Unlinking revokes
the old sessions. Start the panel runtime on every configuration change
so disabled providers' sessions retire. Re-enabling keeps the links but
requires a fresh login.

### Register a custom provider

Use `go.laravel.com/auth/social`, `go.laravel.com/config` and
`github.com/gratiflow/flint-go`. Given the application's Laravel `options`,
independent `accounts`, trusted authority URL and OAuth credentials, register
the driver and explicitly enable it in Flint.

```go
client := config.OAuthClient{ClientID: clientID, ClientSecret: secret}
if options.SocialProviders == nil {
    options.SocialProviders = make(map[social.Provider]social.OAuth2)
}
options.SocialProviders["company"] = social.OAuth2{
    AuthorizeURL: authority + "/authorize",
    TokenURL: authority + "/token",
    Scopes: []string{"openid", "profile"},
    User: social.UserInfo(authority + "/userinfo"),
}
accounts.SocialProviders = []adminauth.SocialProvider{
    {Driver: "company", Label: "Company", Client: client, Source: authority},
}
```

For a different profile schema replace `User` with a function taking
`context.Context` and `social.Token`. Fetch the account from the trusted
API, check the response and return `&social.Profile{ID: record.StableID}`
or an error. Register a distinct driver name per authority. Reserve
`google`, `github` and `microsoft` for the corresponding Laravel drivers.
Overriding those names can give a different authority access to existing
links. `Panel.Run` rejects overrides in `Options.SocialProviders` for built-in
drivers enabled on the panel. Applications using `laravel.New` directly,
site login or an application registration callback must enforce that rule
themselves. Laravel does not expose the resolved driver registry.

The source includes driver, client ID and the configured realm. For custom providers
set Source to the exact issuer and tenant and change it when the trust
boundary changes. Existing subjects then require new links. Keep tokens,
raw profiles and authorization codes out of props, logs and persistent links.

A social profile alone never proves MFA. An optional `VerifyMFA` function
receives the context, stable subject and this exchange's token. Return
`true, nil` only after independently validating fresh evidence of a second
factor for this subject and client. Invalid evidence must return an error.
Absent evidence (`false, nil`) requires an enrolled local factor under
`required`, or under `optional` for an enrolled user. Without enrollment
under `required`, use password login to set up a factor first. Under `off`,
enrollment survives without a local challenge. AuthHub and OIDC still
require their own MFA proof under `required`.

## Connect independent accounts to SSO

A site that already authenticates staff can keep its Laravel login, sessions
and MFA policy. The following settings apply only to independent accounts.

Start with a local administrator. In **Account**, choose **Link** for the
provider, enter the current password and complete any local factor challenge.
Finish sign-in at the provider. Subsequent sign-ins resolve the exact issuer
and subject to the same administrator and check the current local permissions.
Matching an email address never creates a link or an administrator.

Configure one or more sign-in providers in `IndependentAuthConfig.Providers`.
The [optional integrations guide](integrations.md#install-matching-versions)
lists the separate `integrations/oidc` and `integrations/authhub` adapters.
Check which provider type your application uses.

```sh
go list -m github.com/gratiflow/flint-go
go doc github.com/gratiflow/flint-go/adminauth.SSOProvider
```

To add a work login, [prepare existing links](#upgrade-existing-sso-links),
import `github.com/gratiflow/flint-go/integrations/oidc`, construct `oidc.New(work)`
with your confidential client settings, and append it to `accounts.Providers`.
This keeps the original adapter, MFA, mail and recovery settings.

<!-- source: e2etest/admin_sso_providers_test.go | func addWorkLogin -->
```go
func addWorkLogin(accounts flintadminauth.Config, work flintadminauth.SSO) flintadminauth.Config {
    accounts.Providers = append(slices.Clone(accounts.Providers),
        flintadminauth.SSOProvider{Key: "work", Label: "Work account", Adapter: work},
    )
    return accounts
}
```

Use `adminauth.Module(addWorkLogin(accounts, work))` in the same place
as your existing login module. Keep the other modules and policies.
For a panel mounted at `/office`, both adapters must implement
`adminauth.SSOWithCallback`. Register the exact HTTPS origin of your
application with these callback paths.

| Stable key | Callback path in this example |
| --- | --- |
| `default` | `/office/auth/sso/callback` |
| `work` | `/office/auth/sso/work/callback` |

Keys start with a lowercase ASCII letter and contain up to 48 lowercase
letters, digits, underscores or hyphens. Labels must be distinct. You can
change the labels or reorder the list. Keep the key and issuer stable. A
named adapter implements `adminauth.SSOWithCallback`, uses its assigned
callback and returns an unpredictable OAuth state in the redirect. Use a
separate adapter instance, cookie namespace and storage for each client.
Do not share migration names between adapters.

The sign-in page shows the labels in the order you register them. See
the two provider buttons above the password form on
[React desktop](sso-providers-react.png) and [Vue mobile](sso-providers-vue.png).

Each administrator can link one identity per provider. One external
identity can belong to only one administrator, including across aliases.
Unlinking requires fresh confirmation and revokes existing administrator
sessions. Other links and local password sign-in remain available.

### Enforce SSO-only sign-in and coordinated logout

Set `SignInMode: adminauth.SignInSSOOnly` on `adminauth.Config` when every
administrator must authenticate exclusively through configured SSO providers:

```go
login := adminauth.Module(adminauth.Config{
    SignInMode:   adminauth.SignInSSOOnly,
    LogoutMode:   adminauth.LogoutChoice,
    Providers:    []adminauth.SSOProvider{{Key: "work", Label: "Corporate SSO", Adapter: adapter}},
    OwnerSSO:     &adminauth.SSOIdentity{Provider: "work", Issuer: issuerURL, Subject: ownerSub},
    AuthorizeSSO: verifyAllowedSSOUser,
})
```

- **Strict session enforcement:** startup requires at least one provider in
  `Providers`. Password sign-in and password reset routes are disabled, and any
  prior password-backed browser or realtime session without an active SSO proof
  is rejected immediately.
- **No email auto-linking:** bootstrap the first owner either through
  `/auth/register` with `FirstAdminSetupToken` followed by a fresh SSO sign-in,
  or via an explicit `OwnerSSO` pin. Administrator invitations accept through
  fresh SSO verification (`AcceptSSO`), creating an ordinary member without
  starting a session.
- **Fresh SSO re-auth & policy hook:** issuing MCP keys and linking an
  additional SSO provider require fresh SSO re-authentication instead of a
  local password. Supply `AuthorizeSSO func(context.Context, adminauth.SSOProof) error`
  to enforce custom issuer, subject or claim allowlists.
- **Logout modes (`LogoutMode`):** choose `adminauth.LogoutLocal` (default,
  clears local Flint session), `adminauth.LogoutProvider` (also initiates
  provider logout through `adminauth.SSOWithLogout`), or `adminauth.LogoutChoice`
  (offers both options when the provider supports remote logout). Both
  `integrations/authhub` and `integrations/oidc` support `CAFile` for private
  TLS roots (`integrations/oidc` also accepts an in-memory `RootCAs` pool, and
  `integrations/authhub` supports `PostgresSchema` to keep its state tables
  outside `public`). After logout in `SignInSSOOnly`,
  the guest `/login` screen shows an explicit sign-in button without
  auto-redirecting back to the identity provider.

With `LogoutChoice`, **Sign out on this device** ends the local panel session.
**Sign out at the SSO provider** also requests logout from the provider.
With `LogoutProvider` and a provider that supports logout, only the latter
action appears.
The provider decides which other sessions or applications this affects.

### Use OpenID Connect on its own

Use only the `work` entry to run without AuthHub. Configure `Issuer` with the
exact HTTPS issuer, `ClientID` and `ClientSecret`. Register a confidential
authorization-code client with PKCE. The adapter uses OIDC discovery and
checks the signed ID token, audience, issuer, expiry, nonce and subject.
For required MFA set `MFAAMR` to the exact signed authentication method
reference your issuer documents for MFA. Set `FactorSettingsURL` only if the
issuer provides a trusted HTTPS settings page.

The adapter keeps no provider tokens. It uses Laravel encryption and
Secure, HttpOnly cookies. Sign-in lasts at most five minutes and ends
earlier if the ID token expires. Signing out at the issuer alone does
not signal a local revocation. To enforce earlier withdrawal, supply
`CheckSession` for HTTP and realtime checks or use an adapter with a live
session store. Return `adminauth.ErrSSOUnavailable` for temporary failures.

When an adapter reports temporary unavailability, a request that needs
its proof fails closed. Other providers and password sign-in remain
available. Run `go run . flint:doctor --json` and inspect `auth.sso.<key>`.
A warning means the adapter could not confirm readiness. Check its credentials,
migrations and network access. Invalid configuration fails registration.

### Upgrade existing SSO links

1. Verify an independent owner can sign in locally. Stop old writers,
   including workers, and take a consistent database backup. Record each
   linked account, issuer and subject for comparison in a protected location.
2. Give the original adapter the key `default` inside `Providers`. Keep
   the callback registered at `panel.Auth().SSOCallbackPath()`. Use named
   fields in Go configuration literals:

   ```go
   accounts := adminauth.Config{
       Security: security,
       Providers: []adminauth.SSOProvider{
           {Key: "default", Label: "Single sign-on", Adapter: adapter},
       },
   }
   ```
3. Run `go run . migrate`. Flint creates the destination tables in one
   migration, then copies and checks every identity before removing the
   old table. On MySQL a schema change commits separately. If migration
   stops, keep writers offline, correct the reported problem and rerun
   the command. It checks any rows already copied. If the original provider
   is missing, restore it under `default`. Never assign identities by email.
   Compare the migrated triples and check `go run . flint:doctor --strict`
   before enabling traffic.
4. Start the new version on all instances with the same provider list.
   Sign in again, link the second provider and test both sign-in methods.
   Removing an entry and restarting invalidates its pending attempts and
   sessions while keeping its links. Restoring the entry requires a new login.

To roll back, stop new writers, account for any changes made after the backup
and restore the consistent backup with the matching application version.
An old binary cannot represent several identities per administrator.

### Use the AuthHub adapter

AuthHub is one optional adapter. The HTTP startup check runs before the
panel reports readiness. PostgreSQL, MySQL and file-backed SQLite are
supported. Allow at least two database connections when setting a pool
limit. Register the application origin and `panel.Auth().SSOCallbackPath()`
with the issuer. The default is `https://<flint-host>/admin/auth/sso/callback`.
Sign in locally and link an AuthHub account in **Account**.
Panel access continues to depend on that exact issuer and subject. When
Flint requires MFA, AuthHub must supply signed `amr=mfa`. In `optional` mode,
local enrollment governs password sign-in and AuthHub applies its own policy
to SSO. If MFA has not been set up in AuthHub, configure it there and explicitly
start a fresh sign-in.
Limit backend access to the trusted HTTPS ingress when enabling proxy mode.

#### Isolate two SSO stores

Create one `authhub.Provider` per registration. Set `authhub.Config.Connection`
to a name in Laravel's `config.Database.Connections`, for example `staff` or
`partners`. Use separate databases or separate PostgreSQL schemas. Two aliases
of the same tables still share data. Under Laravel Go v0.7.0 the adapter uses
`db.From(db.Connection(ctx, name)).Writer()` for both migration and runtime.
An unknown name stops the operation. Discovery starts on first use and can
be retried if the issuer was unavailable.

The connection name and `PostgresSchema` distinguish migration entries and
cookies. Local logout clears only that provider's cookie. The site's session
and the other provider keep working. Leaving `Connection` empty preserves the
original cookie and migration name. Changing stores does not move sessions.
The host migrator writes its own journal. If the pools differ, the two writes
commit separately. Fix the connection and rerun the migration after a failure.

#### Check an existing PostgreSQL store

With `PostgresSchema`, the adapter creates the SSO tables in the selected schema
and restores the transaction's original `search_path` before Laravel records the
migration. The application's journal can live outside `public`.

On adapter `v0.1.0-rc.5`, this migration could fail with `42P01` or write to a
second `migrations` table in the SSO schema. Before retrying, check the
application's journal and, if present, the SSO journal by **schema-qualified**
name. Look for `2026_12_04_010009_flint_authhub_store` or the name registered
by the application (for example, with an `_admin` suffix). If the entry is
missing or duplicated, check where `sso_example_sessions` and
`sso_example_logins` actually exist before reconciling the two histories.
The adapter does not move sessions or repair past journal entries.

### SSO while editing

A protected HTTP request asks the AuthHub client to verify the current login.
The client can rotate its refresh token as the signed identity proof approaches
expiry. With the SDK defaults the renewal window starts 30 seconds before
the proof expires. There is no SSO timer in the browser. A notification poll
can be the first protected request in that window. The provider's signed
session deadline still applies. Checking a stored proof alone never renews it.

Flint accepts a renewed proof for the same login, issuer and subject only,
and rechecks the linked account, MFA policy and permissions. A concurrent
request can arrive while a refresh is still pending. If SSO verification is
temporarily unavailable before dispatching a mutation, Flint returns HTTP 503 with
`X-Flint-Auth-Rejected: sso-unavailable`. The built-in record editor keeps
the draft in memory and lets the user retry explicitly. An unmarked server
error leaves the write outcome uncertain. Check the record before retrying.

Flint retries a rejected CSRF token once if the server confirms the same
session. After a session change the user must sign in again. The old write
is never submitted automatically, even if the same person returns. Unsaved
fields do not follow the user across a full page reload or another login.

### Recover from an unavailable SSO session

If the provider cannot verify a protected request, Flint returns HTTP 503
and keeps the page data private. On a normal panel page, use **Retry** after
a moment. Another tab may still be rotating the token. If the error persists,
choose **Sign in again** to open the panel's native login page and start a
new AuthHub sign-in. The existing return-path validator allows a return to a
registered panel document. API calls and rejected writes have no retry link.
Save a copy of any unsaved work before leaving the editor.

[React recovery screen](sso-react.png) · [Vue recovery screen](sso-vue.png)

For an incident, match the displayed request ID or the `X-Request-Id` response
header to the warning with `reason=sso_unavailable`, `requestId`, status,
method and route name. `requestCanceled` records whether the request context
had already ended. Flint leaves provider error text, query parameters,
cookies and proofs out of that warning. The SDK reports several conditions as
`ErrUnavailable`. A single warning cannot distinguish a competing refresh,
a failed storage operation or a provider outage. Check the writer database
and provider availability if fresh logins also fail.

<details>
<summary>Security &amp; transport invariants: AuthHub token rotation and browser verification</summary>

The [AuthHub client](https://github.com/assurrussa/gossoclient/tree/v0.7.0)
claims a refresh token before contacting the issuer. An interruption between
that claim and the final write can leave `refresh_state=claimed`. Discovery
can still return HTTP 200. Flint lets an in-flight verification finish after
a tab disconnects. Its verification context uses the earlier of the host deadline
and 12 seconds. The SDK has separate cleanup deadlines for revoking credentials.
An interrupted request cannot use the result to dispatch a write. A process
exit or a failed commit can still interrupt rotation. Never reset a claim to
`ready` or replay the old token. Start a new login through the normal form.

Run `make test-sso` with the Starter browser dependencies and Chromium
installed. This runs React and Vue against disposable SQLite databases, the
standard AuthHub adapter and a local HTTPS OIDC issuer, verifying live token
rotation, concurrent submission, stale CSRF, section conflict, permission
revocation, multi-provider link/unlink, and discovery outage recovery without
external credentials.

</details>

Flint keeps security audit events and logs a shared operation ID. Audit and
delivery records are stored in the installation database. Apply your own
retention and access controls to that database and its backups.

## Use a custom guest layout

With [a custom UI build](sdk.md#prepare-and-build),
register one optional slot in your existing `flintBuild` configuration:

```ts
slots: {
  'flint.guest.layout': './GuestLayout.vue',
},
```

In Vue, render the default slot where the built-in screen should appear:

```vue
<template>
  <div class="auth-page my-auth-layout"><slot /></div>
</template>
```

In React, register `./GuestLayout.tsx` instead:

```tsx
import type { ReactNode } from 'react'

export default function GuestLayout({ children }: { children: ReactNode }) {
  return <div className="auth-page my-auth-layout">{children}</div>
}
```

Keep `auth-page` to reuse Flint's default centering and spacing, or replace
it with your own styles. Place the slot or children outside any host form.
The built-in forms, actions and messages stay intact. This wrapper receives
no form model and applies only to the independent Flint guest screens, not to
the signed-in panel or your site's own login. Without the slot, Flint uses
its built-in guest layout.
