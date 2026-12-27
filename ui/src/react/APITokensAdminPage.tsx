import { Link, router } from '@inertiajs/react'
import { useEffect, useLayoutEffect, useMemo, useState, useSyncExternalStore } from 'react'

import '../shared/apiTokens.css'
import {
  apiTokenView,
  createAPITokensAdmin,
  type APITokensAdminScreen,
} from '../shared/apiTokens.ts'
import type { ShellProps } from '../shared/contracts.ts'
import { useLocale } from './locale.ts'
import { SettingsFrame } from './SettingsFrame.tsx'

export function APITokensAdminPage({
  apiTokensAdmin: screen,
  ...shell
}: ShellProps & { apiTokensAdmin: APITokensAdminScreen }) {
  const { t, language } = useLocale()
  const controller = useMemo(() => createAPITokensAdmin(screen, router), [screen])
  const state = useSyncExternalStore(controller.subscribe, controller.getState)
  useLayoutEffect(controller.start, [controller])

  const [query, setQuery] = useState(screen.query)
  const [status, setStatus] = useState(screen.status)
  const [userId, setUserId] = useState(screen.userId)
  useEffect(() => {
    setQuery(screen.query)
    setStatus(screen.status)
    setUserId(screen.userId)
  }, [screen.query, screen.status, screen.userId])

  const hasFilters = Boolean(screen.query || screen.status !== 'all' || screen.userId)

  return (
    <SettingsFrame
      {...shell}
      title="User API tokens"
      activeSettingsUrl={screen.url}
      back={screen.back}
      backLabel={screen.backLabel}
    >
      <div className="flint-settings-stack flint-api-tokens">
        <div className="flint-api-tokens__toolbar">
          <p className="flint-field-hint">
            {t('Inspect and revoke user personal access tokens. Secret values are never stored or displayed.')}
            {' '}
            ({t('{count} total', { count: state.total })})
          </p>
          {screen.canPrune && screen.pruneUrl && (
            <div className="flint-api-tokens__toolbar-actions">
              <button
                type="button"
                className="flint-button flint-button-secondary"
                disabled={state.busy}
                onClick={() => void controller.prune()}
              >
                {t('Prune expired')}
              </button>
            </div>
          )}
        </div>

        <search className="flint-panel flint-api-tokens-search">
          <form
            method="get"
            action={screen.url}
            aria-label={t('Filter API tokens')}
            onSubmit={event => {
              event.preventDefault()
              controller.applyFilters(query, status, userId)
            }}
          >
            <div className="flint-field">
              <label htmlFor="admin-tokens-q">{t('Search')}</label>
              <input
                id="admin-tokens-q"
                name="q"
                type="search"
                value={query}
                placeholder={t('Token name, owner, or user ID')}
                onChange={event => setQuery(event.target.value)}
              />
            </div>
            <div className="flint-field">
              <label htmlFor="admin-tokens-status">{t('Status')}</label>
              <select
                id="admin-tokens-status"
                name="status"
                value={status}
                onChange={event => setStatus(event.target.value as APITokensAdminScreen['status'])}
              >
                <option value="all">{t('All statuses')}</option>
                <option value="active">{t('Active tokens')}</option>
                <option value="expired">{t('Expired tokens')}</option>
              </select>
            </div>
            <div className="flint-field">
              <label htmlFor="admin-tokens-user">{t('Owner ID')}</label>
              <input
                id="admin-tokens-user"
                name="user_id"
                value={userId}
                autoCorrect="off"
                spellCheck={false}
                onChange={event => setUserId(event.target.value)}
              />
            </div>
            <div className="flint-api-tokens-search__actions">
              <button type="submit" className="flint-button" disabled={state.busy}>
                {t('Apply')}
              </button>
              {hasFilters && (
                <Link href={screen.url} className="flint-button flint-button-secondary">
                  {t('Reset')}
                </Link>
              )}
            </div>
          </form>
        </search>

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
                    <p className="flint-api-token-item__owner">
                      {t('Owner')}: <strong>{item.ownerLabel}</strong>
                      {item.ownerEmail && item.ownerEmail !== item.ownerLabel ? ` (${item.ownerEmail})` : ''}
                      {' · ID '}{item.userId}
                    </p>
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
                  {(item.revokeUrl || item.revokeAllOwnerUrl) && (
                    <div className="flint-api-token-item__actions">
                      {item.revokeUrl && (
                        <button
                          type="button"
                          className="flint-button flint-button-danger"
                          aria-label={`${t('Revoke')} ${item.name}`}
                          disabled={state.busy}
                          onClick={() => void controller.revoke(item)}
                        >
                          {t('Revoke')}
                        </button>
                      )}
                      {item.revokeAllOwnerUrl && (
                        <button
                          type="button"
                          className="flint-button flint-button-secondary"
                          aria-label={`${t('Revoke all for user')} ${item.ownerLabel}`}
                          disabled={state.busy}
                          onClick={() => void controller.revokeAllForOwner(item)}
                        >
                          {t('Revoke all for user')}
                        </button>
                      )}
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        ) : (
          <p className="flint-panel flint-section">{t('No user API tokens found.')}</p>
        )}

        {(screen.previousUrl || screen.nextUrl) && (
          <nav className="flint-pagination" aria-label={t('Pagination')}>
            {screen.previousUrl && (
              <Link href={screen.previousUrl} className="flint-button flint-button-secondary">
                {t('Previous')}
              </Link>
            )}
            {screen.nextUrl && (
              <Link href={screen.nextUrl} className="flint-button flint-button-secondary">
                {t('Next')}
              </Link>
            )}
          </nav>
        )}
      </div>
    </SettingsFrame>
  )
}
