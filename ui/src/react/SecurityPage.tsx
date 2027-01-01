import { Fragment, useEffect, useRef } from 'react'

import { mountSecurityDocument, type AccountSecurityView } from '../shared/accountSecurity.ts'
import type { Localized, ShellProps } from '../shared/contracts.ts'
import { csrfToken } from '../shared/csrf.ts'
import { localized } from '../shared/locale.ts'
import '../shared/security.css'
import { useLocale } from './locale.ts'
import { SettingsFrame } from './SettingsFrame.tsx'

export function SecurityPage({ accountSecurity, accountSecurityMessages, accountSection, ...props }: ShellProps & {
  accountSecurity: AccountSecurityView, accountSecurityMessages?: Localized, accountSection?: string
}) {
  const { language } = useLocale()
  const message = localized(language, accountSecurity.message ?? '', accountSecurityMessages)
  const content = useRef<HTMLElement>(null)
  useEffect(() => {
    if (window.location.hash === '#confirm-email') document.getElementById('confirm-email')?.scrollIntoView()
    if (content.current) return mountSecurityDocument(content.current)
  }, [accountSecurity])

  return (
    <SettingsFrame
      {...props}
      title={accountSecurity.title || (accountSection === 'account' ? 'Account' : 'Security')}
      accountSection={accountSecurity.activeSettingsUrl ? undefined : (accountSection ?? 'security')}
      activeSettingsUrl={accountSecurity.activeSettingsUrl}
    >
      <section ref={content} className="flint-security-content" aria-labelledby="flint-settings-section">
        <div className="security-account">
          {message && <p className="security-message" role="status">{message}</p>}
          {accountSecurity.lockedMessage && <p className="security-message">{accountSecurity.lockedMessage} <a href={accountSecurity.loginUrl}>{accountSecurity.loginLabel}</a></p>}
          {accountSecurity.sections.map(section => <section key={section.id} className="security-section" aria-labelledby={section.id}>
            <h2 id={section.id}>{section.title}</h2>
            {section.text?.map((paragraph, index) => <p key={paragraph} className={section.id === 'security-email-heading' && index === 0 ? 'security-current-email' : undefined}>{paragraph}</p>)}
            {!!section.links?.length && <div className="security-links">
              {section.links.map(link => <a key={link.url + link.label} className={link.secondary ? 'flint-button flint-button-secondary security-action' : 'flint-button security-action'} href={link.url}>{link.label}</a>)}
            </div>}
            {!!section.buttons?.length && <form className="security-form" method="post" action={accountSecurity.action} aria-labelledby={section.id}>
              <input type="hidden" name="_token" value={csrfToken()} autoComplete="off" />
              {section.inputs?.map(input => <Fragment key={input.name}>
                <label>{input.label}
                  <input name={input.name} type={input.type} autoComplete={input.autocomplete} inputMode={input.inputMode}
                    aria-describedby={input.hint ? `${section.id}-${input.name}-hint` : undefined}
                    minLength={input.min} maxLength={input.max} required />
                </label>
                {input.hint && <small className="auth-field-hint" id={`${section.id}-${input.name}-hint`}>{input.hint}</small>}
              </Fragment>)}
              <div className="security-actions">
                {section.buttons.map(button => <button key={button.action} type="submit" className={button.secondary ? 'security-action security-action--secondary' : 'security-action'}
                  name="action" value={button.action}>{button.label}</button>)}
              </div>
            </form>}
          </section>)}
        </div>
      </section>
    </SettingsFrame>
  )
}
