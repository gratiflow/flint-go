import { defineComponent, h, onBeforeUnmount, shallowRef, watch, type PropType } from 'vue'
import { useLocale } from '@gratiflow/flint-vue'
import { createPanel, type TextToolProps } from './controller.js'
import type { DictationOptions } from './engine.js'
import { buttonClass, view } from './view.js'

export type { DictationOptions, TextToolProps }

export function createDictation(options: DictationOptions) {
  const createField = createPanel(options)
  return defineComponent({
    name: 'Dictation',
    props: {
      label: { type: String, required: true },
      locale: { type: String, required: true },
      begin: { type: Function as PropType<TextToolProps['begin']>, required: true },
    },
    setup(props) {
      const field = createField()
      const trigger = shallowRef<HTMLButtonElement>()
      const { locale, t } = useLocale()
      const current = shallowRef(field.state())
      const unsubscribe = field.subscribe(() => { current.value = field.state() })
      watch([() => locale.value.language, () => props.locale], field.cancel, { flush: 'sync' })
      onBeforeUnmount(() => { unsubscribe(); field.cancel() })
      return () => {
        const state = current.value
        const { status, text, keydown, showLanguages, languages, toggle, action, activate } =
          view(field, state, props, locale.value.language, t, () => trigger.value?.focus())
        return h('div', {
          'data-dictation': state.stage, role: 'group', 'aria-label': props.label, onKeydown: keydown,
        }, [
          showLanguages && h('label', [text('language'), h('select', {
            class: 'flint-select', 'aria-label': text('language'), value: state.language,
            onChange: (event: Event) => field.choose((event.currentTarget as HTMLSelectElement).value),
          }, [
            !state.language && h('option', { value: '', disabled: true }, text('choose')),
            ...languages.map(({ code, name }) => h('option', { key: code, value: code }, name)),
          ])]),
          h('div', { role: 'status' }, status),
          state.stage === 'installing' && h('progress', { 'aria-label': status, max: 100, value: state.percent }),
          state.stage === 'preview'
            ? h('textarea', {
              'aria-label': text('transcript'), autocomplete: 'off', spellcheck: false, value: state.text,
              onInput: (event: Event) => field.edit((event.currentTarget as HTMLTextAreaElement).value),
            })
            : state.text && h('div', { dir: 'auto', style: { whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' } }, state.text),
          h('div', { class: 'flint-actions' }, [
            h('button', {
              type: 'button', ref: trigger, class: buttonClass, disabled: toggle.disabled, onClick: toggle.click,
            }, toggle.label),
            action && h('button', {
              type: 'button', class: buttonClass, disabled: action.disabled, onClick: activate,
            }, action.label),
          ]),
        ])
      }
    },
  })
}
