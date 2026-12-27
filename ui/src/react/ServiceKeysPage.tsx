import { router } from '@inertiajs/react'
import { useLayoutEffect, useMemo, useSyncExternalStore } from 'react'

import '../shared/apiTokens.css'
import type { ShellProps } from '../shared/contracts.ts'
import { monitorTime } from '../shared/monitor.ts'
import { createServiceKeys, serviceActions, type ServiceKeysScreen } from '../shared/serviceKeys.ts'
import { useLocale } from './locale.ts'
import { SettingsFrame } from './SettingsFrame.tsx'
import { Badge, Button, Modal } from './uiPrimitives.tsx'

export function ServiceKeysPage({ serviceKeys: screen, ...shell }: ShellProps & { serviceKeys: ServiceKeysScreen }) {
  const { t, language } = useLocale()
  const controller = useMemo(() => createServiceKeys(screen, router), [screen])
  const state = useSyncExternalStore(controller.subscribe, controller.getState)
  useLayoutEffect(controller.start, [controller])
  const { form } = state

  return (
    <SettingsFrame {...shell} title="Service keys" activeSettingsUrl={screen.url} back={screen.back} backLabel={screen.backLabel}>
      <div className="flint-settings-stack flint-api-tokens flint-service-keys">
        <div className="flint-api-tokens__toolbar">
          <p className="flint-field-hint">{t('Service clients use API keys to access resources without a user account.')}</p>
          {screen.canManage && (
            <Button aria-haspopup="dialog" onClick={() => controller.open('create')}>{t(serviceActions.create)}</Button>
          )}
        </div>
        {!screen.clients.length && <p className="flint-panel flint-section">{t('No service clients yet.')}</p>}
        {screen.clients.map(client => (
          <section key={client.id} className="flint-panel" aria-label={client.name}>
            <div className="flint-api-token-item">
              <div className="flint-api-token-item__main">
                <div className="flint-api-token-item__header">
                  <h3>{client.name}</h3>
                  {client.banned && <Badge tone="warning">{t('Access suspended')}</Badge>}
                </div>
                <code className="flint-api-token-item__owner" dir="ltr">{client.id}</code>
                <div className="flint-api-token-chips">
                  {client.scopes.map(scope => <span key={scope} className="flint-api-token-chip">{scope}</span>)}
                  {!client.scopes.length && <span className="flint-field-hint">{t('No scopes')}</span>}
                </div>
              </div>
              <div className="flint-api-token-item__actions">
                {controller.clientActions(client).map(action => (
                  <Button key={action} aria-haspopup="dialog" variant={action === 'issue' ? 'primary' : 'secondary'}
                    aria-label={t(serviceActions[action]) + ' · ' + client.name}
                    onClick={() => controller.open(action, client)}>{t(serviceActions[action])}</Button>
                ))}
              </div>
            </div>
            {!client.keys.length ? <p className="flint-api-token-item flint-field-hint">{t('No service keys yet.')}</p> : (
              <ul className="flint-api-token-list">
                {client.keys.map(key => (
                  <li key={key.id} className="flint-api-token-item">
                    <div className="flint-api-token-item__main">
                      <div className="flint-api-token-item__header">
                        <strong>{key.name}</strong>
                        {key.revoked && <Badge>{t('Key revoked')}</Badge>}
                        {!key.revoked && key.pending && <Badge tone="warning">{t(key.pending.expired ? 'Rotation expired' : 'Rotation pending')}</Badge>}
                      </div>
                      <div className="flint-api-token-item__meta">
                        <code dir="ltr">{key.id}</code>
                        <span>{t('Generation {number}', { number: key.generation })}</span>
                        {!key.revoked && key.pending && (
                          <time dateTime={key.pending.deadline}>
                            {t('Deadline {time}', { time: monitorTime(key.pending.deadline, true, language) })}
                          </time>
                        )}
                      </div>
                      <div className="flint-api-token-chips">
                        {key.scopes.map(scope => <span key={scope} className="flint-api-token-chip">{scope}</span>)}
                        {!key.scopes.length && <span className="flint-field-hint">{t('No scopes')}</span>}
                      </div>
                    </div>
                    <div className="flint-api-token-item__actions">
                      {controller.keyActions(client, key).map(action => (
                        <Button key={action} aria-haspopup="dialog" variant={action === 'revoke' ? 'danger' : 'secondary'}
                          aria-label={t(serviceActions[action]) + ' · ' + key.name}
                          onClick={() => controller.open(action, client, key)}>{t(serviceActions[action])}</Button>
                      ))}
                    </div>
                  </li>
                ))}
              </ul>
            )}
            {client.nextKeysUrl && (
              <div className="flint-api-token-item">
                <a className="flint-button flint-button-secondary" href={client.nextKeysUrl}
                  aria-label={t('Next keys') + ' · ' + client.name}>{t('Next keys')}</a>
              </div>
            )}
          </section>
        ))}
        {(screen.backToClientsUrl || screen.nextUrl) && (
          <nav className="flint-pagination" aria-label={t('Pagination')}>
            {screen.backToClientsUrl && (
              <a className="flint-button flint-button-secondary" href={screen.backToClientsUrl}>{t('Back to clients')}</a>
            )}
            {screen.nextUrl && (
              <a className="flint-button flint-button-secondary" href={screen.nextUrl}>{t('Next clients')}</a>
            )}
          </nav>
        )}
      </div>

      {form && (
        <Modal open title={t(serviceActions[form.action])} onClose={controller.close}>
          <form className="flint-api-tokens flint-service-keys" autoComplete="off" method="post" action={screen.url}
            onSubmit={event => {
              event.preventDefault()
              void controller.submit(new FormData(event.currentTarget))
            }}>
            {form.client && <strong>{form.client.name} · {form.client.id}</strong>}
            {form.key && <strong>{form.key.name} · {form.key.id}</strong>}
            <p className="flint-field-hint">{t(form.description)}</p>
            {form.nameLabel && (
              <div className="flint-field">
                <label htmlFor="service-name">{t(form.nameLabel)}</label>
                <input id="service-name" name="name" required maxLength={256} disabled={state.busy || state.refresh} />
              </div>
            )}
            {form.withDays && (
              <div className="flint-field">
                <label htmlFor="service-days">{t('Lifetime in days (1–{max})', { max: screen.maxDays })}</label>
                <input id="service-days" type="number" name="days" min={1} max={screen.maxDays} required
                  defaultValue={Math.min(30, screen.maxDays)} disabled={state.busy || state.refresh} />
              </div>
            )}
            {!!state.scopes?.length && (
              <fieldset className="flint-api-token-fieldset" disabled={state.busy || state.refresh}>
                <legend>{t('Scopes')}</legend>
                <div className="flint-api-token-scopes">
                  {state.scopes.map(scope => (
                    <label className="flint-api-token-scope" key={scope}>
                      <input type="checkbox" name="scopes" value={scope}
                        defaultChecked={form.action === 'scopes' && form.client?.scopes.includes(scope)} />
                      <span className="flint-api-token-scope__key">{scope}</span>
                    </label>
                  ))}
                </div>
              </fieldset>
            )}
            {state.error && <p className="flint-field-error" role="alert">{t(state.error)}</p>}
            <div className="flint-actions">
              {state.refresh ? <Button onClick={controller.close}>{t('Refresh list')}</Button> : (
                <>
                  <Button type="submit" variant={form.danger ? 'danger' : 'primary'} loading={state.busy}>
                    {t(form.action === 'scopes' ? 'Save' : serviceActions[form.action])}
                  </Button>
                  <Button variant="secondary" disabled={state.busy} onClick={controller.close}>{t('Cancel')}</Button>
                </>
              )}
            </div>
          </form>
        </Modal>
      )}
      {state.token && (
        <Modal open title={t('Save your key now')} onClose={controller.close}>
          <div className="flint-api-tokens">
            <p>{t('This key is shown only once. Store it securely before closing.')}</p>
            <code className="flint-api-token-secret" dir="ltr">{state.token}</code>
            {state.copied && <p role="status">{t('Key copied.')}</p>}
            {state.error && <p className="flint-field-error" role="alert">{t(state.error)}</p>}
            <div className="flint-actions">
              <Button onClick={controller.copy}>{t('Copy key')}</Button>
              <Button variant="secondary" onClick={controller.close}>{t('Close')}</Button>
            </div>
          </div>
        </Modal>
      )}
    </SettingsFrame>
  )
}
