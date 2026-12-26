import type { EditorValue, Field, FieldChoice } from '../shared/contracts.ts'
import { localized } from '../shared/locale.ts'
import { useLocale } from './locale.ts'

export function JSONObjectField({ id, field, value, disabled, errorId, onChange }: {
  id: string
  field: Field
  value?: EditorValue
  disabled: boolean
  errorId?: string
  onChange: (value: EditorValue) => void
}) {
  const { language } = useLocale()
  const subfields = field.jsonObject?.fields ?? []
  const choices = field.jsonObject?.choices ?? {}
  const current = (value && typeof value === 'object' && !Array.isArray(value) ? value : {}) as Record<string, unknown>

  function setSub(key: string, nextVal: unknown) {
    onChange({ ...current, [key]: nextVal } as EditorValue)
  }

  return (
    <fieldset className="flint-json-object" id={id} aria-describedby={errorId} disabled={disabled}>
      <div className="flint-json-object-grid">
        {subfields.map(sf => {
          const subId = `${id}-${sf.key}`
          const subVal = current[sf.key]
          const subLabel = localized(language, sf.label, sf.labels)
          const subChoices: FieldChoice[] | undefined = choices[sf.key]
          return (
            <div key={sf.key} className="flint-field">
              <label htmlFor={subId}>{subLabel}{sf.required && ' *'}</label>
              {subChoices ? (
                <select id={subId} value={String(subVal ?? '')} required={sf.required} disabled={disabled}
                  onChange={e => setSub(sf.key, e.currentTarget.value)}>
                  {!sf.required && <option value="">—</option>}
                  {subChoices.map(c => <option key={c.value} value={c.value}>{localized(language, c.label, c.labels)}</option>)}
                </select>
              ) : sf.kind === 'boolean' ? (
                <input id={subId} type="checkbox" checked={subVal === true} disabled={disabled}
                  onChange={e => setSub(sf.key, e.currentTarget.checked)} />
              ) : sf.kind === 'textarea' ? (
                <textarea id={subId} value={String(subVal ?? '')} required={sf.required} disabled={disabled}
                  onChange={e => setSub(sf.key, e.currentTarget.value)} />
              ) : (
                <input id={subId}
                  type={sf.kind === 'password' ? 'password' : sf.kind === 'date' ? 'date' : sf.kind === 'color' ? 'color' : 'text'}
                  inputMode={sf.kind === 'integer' ? 'numeric' : sf.kind === 'float' ? 'decimal' : undefined}
                  value={subVal == null ? '' : String(subVal)} required={sf.required} disabled={disabled}
                  onChange={e => setSub(sf.key, e.currentTarget.value)} />
              )}
            </div>
          )
        })}
      </div>
    </fieldset>
  )
}
