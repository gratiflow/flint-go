import { useId } from 'react'

import { secretLabels, type SecretProps } from '../shared/oneTimeSecret.ts'
import { useLocale } from './locale.ts'

export function OneTimeSecret({ kind, state, onCopy, onClose }: SecretProps) {
  const id = useId()
  const { t } = useLocale()
  const labels = secretLabels[kind]
  return (
    <section className="flint-panel flint-form flint-one-time-secret" aria-labelledby={id}>
      <h3 id={id}>{t(labels.title)}</h3>
      <p>{t(labels.hint)}</p>
      <code className="flint-api-token-secret" dir="ltr">{state.token}</code>
      {kind === 'mcp' && <p className="flint-field-hint">{t('Set {variable} for the process that runs {command}.',
        { variable: 'FLINT_MCP_TOKEN', command: 'flint:mcp' })}</p>}
      {state.copyStatus === 'copied' && <p role="status">{t(labels.copied)}</p>}
      {state.copyStatus === 'fallback' && <p className="flint-field-error" role="alert">{t(labels.fallback)}</p>}
      <div className="flint-actions">
        <button type="button" className="flint-button" autoFocus onClick={onCopy}>{t(labels.copy)}</button>
        <button type="button" className="flint-button flint-button-secondary" onClick={onClose}>{t('Close')}</button>
      </div>
    </section>
  )
}
