import { createElement } from 'react'
import { router } from '@inertiajs/react'

window.reloadForm = () => new Promise(resolve => router.reload({ onFinish: () => resolve() }))

export default function Tool({ label, begin }) {
  return createElement('button', { type: 'button', onClick: () => { window.insertion = begin() } }, 'Stage ' + label)
}
