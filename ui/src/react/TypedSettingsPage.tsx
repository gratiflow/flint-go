import { useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react'

import type { EditorValue, ShellProps } from '../shared/contracts.ts'
import { localized } from '../shared/locale.ts'
import { createTypedSettingsEditor, type TypedSettings } from '../shared/typedSettings.ts'
import { focusFirstInvalid } from '../shared/writeState.ts'
import { FieldRenderer } from './FieldRenderer.tsx'
import { useDraftGuard } from './hooks.ts'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'

export interface TypedSettingsProps extends ShellProps {
  settings: TypedSettings
}

export function TypedSettingsPage(props: TypedSettingsProps) {
  const { settings } = props
  const { language, t } = useLocale()
  const title = localized(language, settings.title, settings.titles)
  const [editor] = useState(() => createTypedSettingsEditor(settings))
  useLayoutEffect(() => editor.sync(settings), [editor, settings])
  const state = useSyncExternalStore(editor.subscribe, editor.getState)
  const { values, savedSecrets, errors, message, disabled, validation } = state
  const form = useRef<HTMLFormElement>(null)
  useDraftGuard(state.dirty || state.busy, {
    get save() { return editor.getState().disabled ? undefined : () => !!form.current?.reportValidity() && editor.save() },
    revision: editor.getState,
  })
  useLayoutEffect(() => {
    if (validation) focusFirstInvalid(form.current)
  }, [validation])

  return (
    <Shell {...props} title={title} active={settings.url}>
      <header className="flint-heading">
        <h1>{title}</h1>
      </header>
      {settings.description && <p className="flint-muted">{settings.description}</p>}
      <form ref={form} className="flint-panel flint-form" onSubmit={event => { event.preventDefault(); void editor.save() }}>
        {message && <p className="flint-alert" tabIndex={-1} role="alert">{t(message)}</p>}
        {settings.fields.map(field => {
          const withPlaceholder = field.kind === 'password' && savedSecrets[field.key] && !field.placeholder
            ? { ...field, placeholder: '••••••••' }
            : field
          return (
            <FieldRenderer
              key={field.key}
              field={withPlaceholder}
              value={values[field.key] as EditorValue}
              choices={settings.choices?.[field.key]}
              record={values}
              error={errors[field.key]}
              disabled={disabled}
              onChange={next => editor.change(field.key, next)}
            />
          )
        })}
        {settings.saveUrl && (
          <div className="flint-actions">
            <button className="flint-button" type="submit" disabled={disabled}>{t('Save')}</button>
          </div>
        )}
      </form>
    </Shell>
  )
}
