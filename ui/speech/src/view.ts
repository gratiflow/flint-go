import type { DictationField, State, TextToolProps } from './controller.js'
import { english, type Message } from './messages.js'

type Translate = (key: string, values?: Record<string, string>) => string

export function view(field: DictationField, state: State, props: TextToolProps, ui: string, t: Translate,
  focusTrigger: () => void) {
  function text(key: Message, values?: Record<string, string>) {
    const id = 'dictation.' + key
    const translated = t(id, values)
    // Flint returns the key itself for a language without a registered message.
    return translated !== id ? translated : english[key].replace(/\{(\w+)\}/g, (_, name) => values?.[name] ?? '')
  }

  const { stage, notice, language, percent, size } = state
  const open = () => field.open(props.locale, ui)
  function cancel() {
    focusTrigger()
    field.cancel()
  }
  const toggle = stage === 'idle'
    ? { label: text('dictate', { label: props.label }), disabled: state.blocked, click: open }
    : { label: text('cancel'), disabled: false, click: cancel }
  function primaryAction() {
    switch (stage) {
      case 'missing': return { label: text('install'), click: field.install }
      case 'ready': return { label: text('start'), disabled: !language, click: () => field.start(props.begin) }
      case 'recording': return { label: text('stop'), click: field.stop }
      case 'preview': return { label: text('insert'), click: field.insert }
      case 'error': return { label: text('retry'), click: open }
    }
  }
  const action = primaryAction()
  function activate(event: Pick<MouseEvent, 'detail'>) {
    if (!action || event.detail > 1) return
    // Keep focus inside the field when the current action disappears during a wait.
    // Flint owns focus after insertion, and a rejected preview stays editable.
    if (stage !== 'preview') focusTrigger()
    void action.click()
  }
  const status = notice ? text(notice)
    : stage === 'error' || stage === 'idle' ? ''
    : stage === 'recording' && state.cue ? text(state.cue)
    : stage === 'ready' && !language ? text('choose')
    : text(stage, { size: (size / 1_000_000).toFixed(2), percent: String(percent) })

  function keydown(event: Pick<KeyboardEvent, 'key' | 'repeat' | 'target' | 'preventDefault' | 'stopPropagation'>) {
    if (event.key === 'Escape' && stage !== 'idle') {
      event.preventDefault()
      event.stopPropagation()
      cancel()
    }
    if (event.repeat && event.key === 'Enter' && event.target instanceof HTMLButtonElement) event.preventDefault()
  }

  function languageName(code: string) {
    try { return new Intl.DisplayNames([ui], { type: 'language' }).of(code) ?? code }
    catch { return code }
  }

  const showLanguages = stage === 'missing' || stage === 'ready'
  const languages = showLanguages ? state.languages.map(code => ({ code, name: languageName(code) })) : []
  return { text, status, keydown, toggle, action, activate, showLanguages, languages }
}

export const buttonClass = 'flint-button flint-button-secondary flint-button-sm'
