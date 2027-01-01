import type { Localized, ShellProps } from './contracts.ts'

export interface SecurityPageProps extends ShellProps {
  accountSecurity: AccountSecurityView
  accountSecurityMessages?: Localized
  accountSecurityCompleted?: string
  accountSection?: string
  back?: string
  backLabel?: string
}

export interface AccountSecurityView {
  action: string
  title?: string
  activeSettingsUrl?: string
  message?: string
  lockedMessage?: string
  loginUrl?: string
  loginLabel?: string
  sections: Array<{
    id: string
    title: string
    text?: string[]
    links?: Array<{ url: string; label: string; secondary?: boolean }>
    inputs?: Array<{
      name: string
      label: string
      hint?: string
      type?: string
      autocomplete?: string
      inputMode?: 'numeric'
      min?: number
      max?: number
    }>
    buttons?: Array<{ action: string; label: string; secondary?: boolean }>
  }>
}

// A partial locale reload refreshes the form, but keeps this visit's result.
export function securitySections(view: AccountSecurityView, completed?: string): AccountSecurityView['sections'] {
  if (!completed) return view.sections
  return view.sections.map(section => section.id === completed
    ? { id: section.id, title: section.title, links: section.links }
    : section)
}

// Both settings and guest forms use native document navigation. A cached
// document must never restore a code, setup key, or previous form submission.
export function mountSecurityDocument(root: HTMLElement, clearGuest?: () => void) {
  const notice = root.querySelector<HTMLElement>('[role="alert"], [role="status"]')
  const focus = notice ?? (root.querySelector('.auth-key, .auth-codes') ? root.querySelector('h1') : null)
  if (focus) {
    focus.tabIndex = -1
    focus.focus()
  }
  const clear = () => {
    root.querySelectorAll<HTMLInputElement>('form input:not([name="_token"])').forEach(input => {
      input.value = input.defaultValue = ''
    })
    root.querySelectorAll('.auth-qr, .auth-key, .auth-codes').forEach(element => element.replaceChildren())
    clearGuest?.()
  }
  const restore = (event: PageTransitionEvent) => {
    if (!event.persisted) return
    // Reload could replay a native POST. Recheck the session with a GET.
    const url = new URL(location.href)
    url.hash = ''
    location.replace(url.href)
  }
  window.addEventListener('pagehide', clear)
  window.addEventListener('pageshow', restore)
  return () => {
    window.removeEventListener('pagehide', clear)
    window.removeEventListener('pageshow', restore)
  }
}
