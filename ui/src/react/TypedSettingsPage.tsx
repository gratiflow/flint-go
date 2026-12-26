import { useState } from 'react'

import type { EditorValue, Field, FieldChoice, Localized, ShellProps, Values } from '../shared/contracts.ts'
import { notifyServer } from '../shared/feedback.ts'
import { localized } from '../shared/locale.ts'
import { requestJSON } from '../shared/request.ts'
import { FieldRenderer } from './FieldRenderer.tsx'
import { useDraftGuard } from './hooks.ts'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'

export interface TypedSettingsProps extends ShellProps {
  settings: {
    id: string
    title: string
    titles?: Localized
    description?: string
    url: string
    saveUrl?: string
    revision: string
    fields: Field[]
    values: Values
    choices?: Record<string, FieldChoice[]>
    hasSavedValues?: Record<string, boolean>
  }
}

export function TypedSettingsPage(props: TypedSettingsProps) {
  const { settings } = props
  const { language, t } = useLocale()
  const title = localized(language, settings.title, settings.titles)
  const [values, setValues] = useState<Values>(() => ({ ...settings.values }))
  const [revision, setRevision] = useState(settings.revision)
  const [savedSecrets, setSavedSecrets] = useState<Record<string, boolean>>(() => ({ ...settings.hasSavedValues }))
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [dirty, setDirty] = useState(false)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  useDraftGuard(dirty)

  async function save(event: React.FormEvent) {
    event.preventDefault()
    if (!settings.saveUrl || busy) return
    setBusy(true)
    setErrors({})
    setMessage('')
    try {
      const { response, data } = await requestJSON<{
        revision?: string
        values?: Values
        hasSavedValues?: Record<string, boolean>
        errors?: Record<string, string>
        message?: string
      }>(settings.saveUrl, 'POST', { revision, values })
      if (!response.ok) {
        if (data.errors) setErrors(data.errors)
        setMessage(data.message || t('Check the submitted fields.'))
        return
      }
      if (data.revision) setRevision(data.revision)
      if (data.values) setValues(data.values)
      if (data.hasSavedValues) setSavedSecrets(data.hasSavedValues)
      setDirty(false)
      notifyServer(data.notification)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Shell {...props} title={title} active={settings.url}>
      <header className="flint-heading">
        <h1>{title}</h1>
      </header>
      {settings.description && <p className="flint-muted">{settings.description}</p>}
      {message && <p className="flint-alert" role="alert">{message}</p>}
      <form className="flint-panel flint-form" onSubmit={e => void save(e)}>
        <fieldset disabled={busy || !settings.saveUrl}>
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
                disabled={busy || !settings.saveUrl}
                onChange={next => {
                  setValues(prev => ({ ...prev, [field.key]: next }))
                  setDirty(true)
                  setErrors(prev => {
                    if (!prev[field.key]) return prev
                    const copy = { ...prev }
                    delete copy[field.key]
                    return copy
                  })
                }}
              />
            )
          })}
          {settings.saveUrl && (
            <div className="flint-actions">
              <button className="flint-button" type="submit" disabled={busy}>{t('Save')}</button>
            </div>
          )}
        </fieldset>
      </form>
    </Shell>
  )
}
