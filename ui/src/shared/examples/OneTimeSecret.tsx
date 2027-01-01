import { useRef } from 'react'
import { OneTimeSecret, useOneTimeSecret } from '@gratiflow/flint-react'

export default function Example() {
  const trigger = useRef<HTMLButtonElement>(null)
  const { state, reveal, copy, toggleConcealed, close } = useOneTimeSecret({ concealable: true })
  if (!state.visible) {
    return (
      <button ref={trigger} type="button" className="flint-button" onClick={() => reveal('flint_demo_once_9f2a')}>
        Create demo secret
      </button>
    )
  }
  return (
    <OneTimeSecret state={state} concealable title="Save your integration secret"
      hint="Copy it to your secret manager before closing."
      onCopy={copy} onToggleConcealed={toggleConcealed} onClose={close}
      focusReturn={() => trigger.current} />
  )
}
