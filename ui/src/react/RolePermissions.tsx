import { useState } from 'react'

import {
  groupSelection, permissionGroups, permissionTemplates, selectedChoices, templateChanges, visibleChoices, withChoices,
  type PermissionTemplate,
} from '../shared/accessPermissions.ts'
import { useLocale } from './locale.ts'

export function RolePermissions({ permissions, saved, templates, onSelectTemplate }: {
  permissions: string[]; saved: string[]; templates?: PermissionTemplate[] | null; onSelectTemplate?: () => void
}) {
  const { t } = useLocale()
  const [selected, setSelected] = useState(() => selectedChoices(permissions, saved))
  const [search, setSearch] = useState('')
  const [previewID, setPreviewID] = useState('')
  const choices = permissionTemplates(permissions, templates, t)
  const preview = choices.find(item => item.id === previewID)
  const groups = permissionGroups(permissions, t).map(group => ({
    group, visible: visibleChoices(group, search), ...groupSelection(group, selected),
  })).filter(({ visible }) => visible.length)
  function applyTemplate(keys: string[]) {
    setSelected(new Set(keys))
    setPreviewID('')
    setSearch('')
    onSelectTemplate?.()
  }
  return (
    <fieldset className="flint-permissions">
      <legend>{t('Permissions')}</legend>
      {permissions.length ? <>
        {(choices.length > 0 || selected.size > 0) && <div className="flint-permission-templates" role="group" aria-label={t('Permission templates')}>
          {choices.length > 0 && <span className="flint-permission-templates-label">{t('Templates')}:</span>}
          {choices.map(tpl => (
            <button key={tpl.id} type="button" className="flint-button flint-button-secondary flint-button-sm"
              aria-expanded={preview?.id === tpl.id}
              onClick={() => setPreviewID(preview?.id === tpl.id ? '' : tpl.id)}>{tpl.label}</button>
          ))}
          {selected.size > 0 && (
            <button type="button" className="flint-button flint-button-secondary flint-button-sm"
              onClick={() => applyTemplate([])}>{t('Clear')}</button>
          )}
        </div>}
        {preview && <div className="flint-permission-preview" role="group" aria-label={preview.label}>
          <strong>{preview.label}</strong>
          {templateChanges(preview.keys, selected, t).map(({ label, keys }) => (
            <div key={label}>
              <span>{label}</span>
              {keys.map(key => <code key={key}>{key}</code>)}
            </div>
          ))}
          <div className="flint-actions">
            <button type="button" className="flint-button flint-button-sm"
              onClick={() => applyTemplate(preview.keys)}>{t('Apply template')}</button>
            <button type="button" className="flint-button flint-button-secondary flint-button-sm"
              onClick={() => setPreviewID('')}>{t('Close')}</button>
          </div>
        </div>}
        <div className="flint-permissions-toolbar">
          <div className="flint-field">
            <label htmlFor="access-permission-search">{t('Find a permission')}</label>
            <input type="search" id="access-permission-search" value={search} onChange={e => setSearch(e.currentTarget.value)}
              onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }} />
          </div>
          <span role="status" className="flint-permission-total">{t('{selected} of {total} selected', { selected: selected.size, total: permissions.length })}</span>
        </div>
        {!groups.length && <p>{t('No matching permissions. Your selection is unchanged.')}</p>}
        {groups.some(({ group, visible }) => group.choices.length !== visible.length) &&
          <small>{t('Clear the search to select an entire group.')}</small>}
        {groups.map(({ group, visible, count, state }) => (
          <div className="flint-permission-group" key={group.key} data-selection={state}>
            <div className="flint-permission-header">
              <label>
                <input type="checkbox" checked={state === 'all'} ref={el => { if (el) el.indeterminate = state === 'partial' }}
                  disabled={visible.length !== group.choices.length}
                  onChange={e => setSelected(withChoices(selected, group.choices.map(c => c.key), e.currentTarget.checked))} />
                <strong>{group.label}</strong>
              </label>
              <span className="flint-permission-count">{t('{selected} of {total} selected', { selected: count, total: group.choices.length })}</span>
            </div>
            <div className="flint-permission-choices">
              {visible.map(({ key, label }) => <label key={key}>
                <input type="checkbox" checked={selected.has(key)}
                  onChange={e => setSelected(withChoices(selected, [key], e.currentTarget.checked))} />
                <span>{label}<code>{key}</code></span>
              </label>)}
            </div>
          </div>
        ))}
      </> : <p>{t('No permissions.')}</p>}
      {Array.from(selected, key => <input key={key} type="hidden" name="permission" value={key} />)}
    </fieldset>
  )
}
