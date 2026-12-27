import { router } from '@inertiajs/react'
import { useLayoutEffect, useMemo, useSyncExternalStore } from 'react'

import '../shared/apiTokens.css'
import {
  apiTokenView,
  createAPITokens,
  lifetimeLabel,
  scopeDescription,
  scopeLabel,
  type APITokensScreen,
} from '../shared/apiTokens.ts'
import type { ShellProps } from '../shared/contracts.ts'
import { useLocale } from './locale.ts'
import { SettingsFrame } from './SettingsFrame.tsx'

export function APITokensPage({ apiTokens: screen, ...shell }: ShellProps & { apiTokens: APITokensScreen }) {
  const { t, language } = useLocale()
  const controller = useMemo(() => createAPITokens(screen, router), [screen])
  const state = useSyncExternalStore(controller.subscribe, controller.getState)
  useLayoutEffect(controller.start, [controller])
  const idle = !state.creating && !state.revokingAll && !state.token && !state.busy

  const fieldPrefix = state.creating ? 'api-token' : 'api-token-revoke-all'

  return (
    <SettingsFrame
      {...shell}
      title="API tokens"
      activeSettingsUrl={screen.issueUrl}
      back={screen.back}
      backLabel={screen.backLabel}
    >
      <div className="flint-settings-stack flint-api-tokens">
        <div className="flint-api-tokens__toolbar">
          <p className="flint-field-hint">
            {screen.unavailableReason
              ? t(screen.unavailableReason)
              : t('Create personal access tokens to authenticate external API clients with scoped permissions.')}
          </p>
          <div className="flint-api-tokens__toolbar-actions">
            {screen.ssoReauthUrl && !screen.freshSso && (
              <a href={screen.ssoReauthUrl} className="flint-button flint-button-secondary">
                {t('Re-authenticate with SSO')}
              </a>
            )}
            {screen.canIssue && idle && (
              <button type="button" className="flint-button" onClick={controller.open}>
                {t('Create token')}
              </button>
            )}
            {screen.revokeAllUrl && idle && state.tokens.length > 0 && (
              <button type="button" className="flint-button flint-button-danger" onClick={controller.openRevokeAll}>
                {t('Revoke all')}
              </button>
            )}
          </div>
        </div>

        {(state.creating || (state.revokingAll && screen.revokeAllUrl)) && (
          <form
            ref={controller.bindForm}
            className="flint-panel flint-form"
            method="post"
            action={state.creating ? screen.issueUrl : screen.revokeAllUrl}
            autoComplete="off"
            aria-labelledby={state.creating ? 'api-token-create-heading' : 'api-token-revoke-all-heading'}
            onSubmit={event => {
              event.preventDefault()
              if (state.creating) void controller.submit(event.currentTarget)
              else void controller.submitRevokeAll(event.currentTarget)
            }}
          >
            {state.creating ? (
              <>
                <h3 id="api-token-create-heading">{t('Create API token')}</h3>
                <div className="flint-field">
                  <label htmlFor="api-token-name">{t('Token name')}</label>
                  <input id="api-token-name" name="name" maxLength={80} required autoFocus />
                </div>

                {screen.lifetimes.length > 0 && (
                  <div className="flint-field">
                    <label htmlFor="api-token-days">{t('Expiration')}</label>
                    <select id="api-token-days" name="days" defaultValue={String(screen.defaultLifetimeDays)}>
                      {screen.lifetimes.map(lt => (
                        <option key={lt.days} value={String(lt.days)}>
                          {lifetimeLabel(lt, language)}
                        </option>
                      ))}
                    </select>
                  </div>
                )}

                <fieldset className="flint-api-token-fieldset">
                  <legend>{t('Scopes')}</legend>
                  <div className="flint-api-token-scopes">
                    {screen.scopes.map(scope => {
                      const checked = state.selectedScopes.includes(scope.key)
                      const desc = scopeDescription(scope, language)
                      return (
                        <label key={scope.key} className="flint-api-token-scope">
                          <input
                            type="checkbox"
                            name="scopes"
                            value={scope.key}
                            checked={checked}
                            disabled={state.busy || state.wildcard}
                            onChange={event => controller.toggleScope(scope.key, event.target.checked)}
                          />
                          <span className="flint-api-token-scope__body">
                            <strong>{scopeLabel(scope, language)}</strong>
                            <span className="flint-api-token-scope__key">{scope.key}</span>
                            {desc && <small className="flint-field-hint">{desc}</small>}
                          </span>
                        </label>
                      )
                    })}
                    {screen.allowWildcard && (
                      <label className="flint-api-token-scope">
                        <input
                          type="checkbox"
                          name="wildcard"
                          value="1"
                          checked={state.wildcard}
                          disabled={state.busy}
                          onChange={event => controller.toggleWildcard(event.target.checked)}
                        />
                        <span className="flint-api-token-scope__body">
                          <strong>{t('Full access (*)')}</strong>
                          <span className="flint-api-token-scope__key">*</span>
                          <small className="flint-field-hint">{t('Grants every API scope available to your account.')}</small>
                        </span>
                      </label>
                    )}
                  </div>
                </fieldset>
              </>
            ) : (
              <>
                <h3 id="api-token-revoke-all-heading">{t('Revoke all API tokens')}</h3>
                <p className="flint-field-hint">
                  {t('Every personal access token for your account will stop working immediately.')}
                </p>
              </>
            )}

            {!screen.freshSso && (
              <div className="flint-field">
                <label htmlFor={`${fieldPrefix}-current`}>{t('Current password')}</label>
                <input id={`${fieldPrefix}-current`} name="current" type="password" required autoFocus={state.revokingAll}
                  autoComplete="current-password" disabled={state.busy} />
              </div>
            )}
            {screen.requiresMfa && (
              <div className="flint-field">
                <label htmlFor={`${fieldPrefix}-code`}>{t(controller.codeLabel)}</label>
                <input id={`${fieldPrefix}-code`} name="code" type="password" required maxLength={32}
                  autoFocus={state.revokingAll && screen.freshSso} autoComplete="one-time-code" disabled={state.busy} />
              </div>
            )}
            <div className="flint-actions">
              <button type="submit" className={state.creating ? 'flint-button' : 'flint-button flint-button-danger'} disabled={state.busy}>
                {t(state.creating ? 'Create token' : 'Revoke all')}
              </button>
              {screen.requiresMfa && screen.sendCodeUrl && (
                <button type="button" className="flint-button flint-button-secondary" disabled={state.busy} onClick={controller.sendCode}>
                  {t('Send verification code')}
                </button>
              )}
              <button type="button" className="flint-button flint-button-secondary" disabled={state.busy} onClick={controller.close}>
                {t('Cancel')}
              </button>
            </div>
          </form>
        )}

        {state.token && (
          <section className="flint-panel flint-form" aria-labelledby="api-token-issued">
            <h3 id="api-token-issued">{t('Save your API token now')}</h3>
            <p>{t('You can only see this token once. Store it securely and send it in the Authorization: Bearer header.')}</p>
            <code className="flint-api-token-secret" dir="ltr">{state.token}</code>
            <div className="flint-actions">
              <button type="button" className="flint-button" autoFocus onClick={controller.copy}>
                {t('Copy token')}
              </button>
              <button type="button" className="flint-button flint-button-secondary" onClick={controller.close}>
                {t('Close')}
              </button>
            </div>
          </section>
        )}

        {state.error ? (
          <p className="flint-field-error" role="alert">{t(state.error)}</p>
        ) : (
          state.notice && <p role="status">{t(state.notice)}</p>
        )}

        {state.tokens.length > 0 ? (
          <ul className="flint-panel flint-api-token-list">
            {state.tokens.map(item => {
              const view = apiTokenView(item, language)
              return (
                <li key={item.id} className="flint-api-token-item">
                  <div className="flint-api-token-item__main">
                    <div className="flint-api-token-item__header">
                      <h3>{item.name}</h3>
                      <span className="flint-record-badge" data-tone={view.tone}>{view.status}</span>
                    </div>
                    <div className="flint-api-token-chips">
                      {item.scopes.map(scope => (
                        <span key={scope} className="flint-api-token-chip">
                          {scope === '*' ? t('Full access (*)') : scope}
                        </span>
                      ))}
                    </div>
                    <div className="flint-api-token-item__meta">
                      <time dateTime={item.createdAt}>{view.created}</time>
                      <span>{view.lastUsed}</span>
                      <span>{view.expires}</span>
                    </div>
                  </div>
                  {item.revokeUrl && (
                    <div className="flint-api-token-item__actions">
                      <button
                        type="button"
                        className="flint-button flint-button-danger"
                        aria-label={`${t('Revoke')} ${item.name}`}
                        disabled={!idle}
                        onClick={() => void controller.revoke(item)}
                      >
                        {t('Revoke')}
                      </button>
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        ) : (
          !state.creating && !screen.unavailable && (
            <p className="flint-panel flint-section">{t('No API tokens yet.')}</p>
          )
        )}
      </div>
    </SettingsFrame>
  )
}
