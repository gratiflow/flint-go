import { lazy, Suspense, useLayoutEffect, useState, useSyncExternalStore } from 'react'

import { collectionDialog, createCollectionActionButton, type CollectionActionButtonProps } from '../shared/collectionActionButton.ts'
import { collectionActionControl } from '../shared/recordActions.ts'
import { Icon } from './Icon.tsx'
import { useLocale } from './locale.ts'

const ActionDialog = lazy(async () => ({ default: (await import('./ActionDialog.tsx')).ActionDialog }))

export function CollectionActionButton(props: CollectionActionButtonProps) {
  const { language, t } = useLocale()
  const [actions] = useState(createCollectionActionButton)
  const state = useSyncExternalStore(actions.subscribe, actions.getState)
  useLayoutEffect(() => actions.sync(props))
  if (!props.action?.url) return null
  const control = collectionActionControl(props.action, language)
  const dialog = collectionDialog(state, props, language)
  return <>
    {state.phase === 'refreshFailed' ? <span className="flint-action-retry">
      <span role="alert">{t('Action completed. Could not refresh the list.')}</span>
      <button type="button" className="flint-button flint-button-secondary"
        onClick={() => void actions.refresh(props)}>{t('Refresh list')}</button>
    </span> : <button type="button" data-collection-action={control.action.key} aria-haspopup="dialog"
      className={'flint-button ' + (control.action.danger ? 'flint-button-danger' : 'flint-button-secondary')}
      disabled={props.disabled || state.phase === 'refreshing'} data-flint-tooltip={control.action.tooltip && t(control.action.tooltip)}
      onClick={event => actions.begin(props, event.currentTarget)}>
      {control.icon && <Icon name={control.icon} />}{control.label}
    </button>}
    {state.draft && !state.hidden && <Suspense fallback={<span role="status">{t('Loading…')}</span>}>
      <ActionDialog draft={state.draft} busy={dialog.locked} collection={dialog} select={actions.select}
        focusFallback={props.focusFallback} cancel={actions.cancel} change={actions.change} submit={() => void actions.submit(props)} />
    </Suspense>}
  </>
}
