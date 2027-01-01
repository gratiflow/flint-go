import { useId, useState } from 'react'

import { oneTimeSecretView, type OneTimeSecretProps } from '../shared/oneTimeSecret.ts'
import { restoreFocus } from '../shared/writeState.ts'
import { useLocale } from './locale.ts'

export function OneTimeSecret(props: OneTimeSecretProps) {
  const id = useId()
  const { t } = useLocale()
  const [hiddenGeneration, setHiddenGeneration] = useState<number>()
  const { kind, state, onCopy, onClose, focusReturn, onToggleConcealed } = props
  const { labels, generation, expired, concealed, showToggle, toggleDisabled } = oneTimeSecretView(props, hiddenGeneration)
  if (!state.token && !expired) return null

  function toggle() {
    if (onToggleConcealed) onToggleConcealed()
    else setHiddenGeneration(concealed ? undefined : generation)
  }

  function close() {
    onClose()
    if (focusReturn) queueMicrotask(() => restoreFocus(focusReturn))
  }

  return (
    <section className="flint-panel flint-form flint-one-time-secret" aria-labelledby={id}>
      {expired ? <p id={id} role="status">{t(labels.expired)}</p> : (
        <>
          <h3 id={id}>{t(labels.title)}</h3>
          <p>{t(labels.hint)}</p>
          <code className="flint-api-token-secret" dir="ltr" data-concealed={concealed ? 'true' : undefined}>
            {concealed ? '••••••••••••••••' : state.token}
          </code>
          {kind === 'mcp' && <p className="flint-field-hint">{t('Set {variable} for the process that runs {command}.',
            { variable: 'FLINT_MCP_TOKEN', command: 'flint:mcp' })}</p>}
          {state.copyStatus === 'copied' && <p role="status">{t(labels.copied)}</p>}
          {state.copyStatus === 'fallback' && <p className="flint-field-error" role="alert">{t(labels.fallback)}</p>}
        </>
      )}
      <div className="flint-actions">
        {!expired && <button type="button" className="flint-button" autoFocus onClick={onCopy}>{t(labels.copy)}</button>}
        {!expired && showToggle && (
          <button type="button" className="flint-button flint-button-secondary" aria-pressed={!concealed}
            disabled={toggleDisabled} onClick={toggle}>
            {t(concealed ? labels.reveal : labels.hide)}
          </button>
        )}
        <button type="button" className="flint-button flint-button-secondary" onClick={close}>{t(labels.close)}</button>
      </div>
    </section>
  )
}
