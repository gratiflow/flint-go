import { useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'
import { useLocale } from '@gratiflow/flint-react'
import { createPanel, type TextToolProps } from './controller.js'
import type { DictationOptions } from './engine.js'
import { buttonClass, view } from './view.js'

export type { DictationOptions, TextToolProps }

export function createDictation(options: DictationOptions) {
  const createField = createPanel(options)
  return function Dictation(props: TextToolProps) {
    const [field] = useState(createField)
    const trigger = useRef<HTMLButtonElement>(null)
    const { language, t } = useLocale()
    const state = useSyncExternalStore(field.subscribe, field.state)
    useLayoutEffect(() => field.cancel, [field, language, props.locale])
    const { status, text, keydown, showLanguages, languages, toggle, action, activate } =
      view(field, state, props, language, t, () => trigger.current?.focus())
    return <div data-dictation={state.stage} role="group" aria-label={props.label} onKeyDown={keydown}>
      {showLanguages && <label>{text('language')}
        <select className="flint-select" aria-label={text('language')} value={state.language}
          onChange={event => field.choose(event.currentTarget.value)}>
          {!state.language && <option value="" disabled>{text('choose')}</option>}
          {languages.map(({ code, name }) => <option key={code} value={code}>{name}</option>)}
        </select>
      </label>}
      <div role="status">{status}</div>
      {state.stage === 'installing' && <progress aria-label={status} max={100} value={state.percent} />}
      {state.stage === 'preview'
        ? <textarea aria-label={text('transcript')} autoComplete="off" spellCheck={false}
            value={state.text} onChange={event => field.edit(event.currentTarget.value)} />
        : state.text && <div dir="auto" style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{state.text}</div>}
      <div className="flint-actions">
        <button type="button" ref={trigger} className={buttonClass} disabled={toggle.disabled}
          onClick={toggle.click}>{toggle.label}</button>
        {action && <button type="button" className={buttonClass} disabled={action.disabled}
          onClick={activate}>{action.label}</button>}
      </div>
    </div>
  }
}
