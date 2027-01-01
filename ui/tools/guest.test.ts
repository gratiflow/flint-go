import assert from 'node:assert/strict'
import test from 'node:test'

import { mountSecurityDocument, securitySections } from '../src/shared/accountSecurity.ts'
import { guestLocales, guestView, initializeGuestDocument } from '../src/shared/guest.ts'

test('a language reload cannot reopen a committed form before a fresh visit', () => {
  const links = [{ url: '/settings/api-tokens', label: 'Управление моими API-токенами' }]
  const sessions = { id: 'sessions', title: 'Сеансы', buttons: [{ action: 'logout', label: 'Выйти' }] }
  const password = {
    id: 'password', title: 'Смена пароля', links, text: ['Введите пароль'],
    buttons: [{ action: 'change', label: 'Сменить' }], inputs: [{ name: 'current_password', label: 'Текущий пароль' }],
  }
  const view = { action: '/settings/security', sections: [sessions, password] }
  assert.deepEqual(securitySections(view, 'password'), [sessions, { id: 'password', title: password.title, links }])
  assert.deepEqual(securitySections(view), [sessions, password])
})

test('guestLocales prefers server-configured locales and falls back to legacy english/russian links', () => {
  assert.deepEqual(guestLocales({
    locales: [
      { code: 'en', label: 'English', shortLabel: 'EN', url: '?lang=en' },
      { code: 'de', label: 'Deutsch', shortLabel: 'DE', url: '?lang=de' },
    ],
    theme: '?theme=dark',
    themeLabel: 'Theme',
  }), [
    { code: 'en', label: 'English', shortLabel: 'EN', url: '?lang=en' },
    { code: 'de', label: 'Deutsch', shortLabel: 'DE', url: '?lang=de' },
  ])
  assert.deepEqual(guestLocales({
    english: '?lang=en',
    russian: '?lang=ru',
    theme: '?theme=dark',
    themeLabel: 'Theme',
  }), [
    { code: 'en', label: 'English', shortLabel: 'EN', url: '?lang=en' },
    { code: 'ru', label: 'Русский', shortLabel: 'RU', url: '?lang=ru' },
  ])
})

test('guest password guidance remains in private form data when an invitation proof is consumed', t => {
  const proof = 'a'.repeat(64)
  const view = { codes: [], forms: [{ fields: [{ name: 'proof' }, { name: 'password', hint: 'Password limits' }] }] }
  let removed = false
  let nextURL = ''
  const carrier = { textContent: JSON.stringify({ screen: 'invitation', view }), remove() { removed = true } }
  const globals = {
    document: { getElementById: (id: string) => id === 'flint-document-data' ? carrier : null, querySelector: () => null },
    location: { pathname: '/panel/invitation', search: '?lang=en', hash: '#proof=' + proof },
    history: { state: {}, replaceState(_state: unknown, _title: string, url: string) { nextURL = url } },
  }
  Object.assign(globalThis, globals)
  t.after(() => { for (const key of Object.keys(globals)) Reflect.deleteProperty(globalThis, key) })
  initializeGuestDocument()
  assert.equal(removed, true)
  assert.equal(nextURL, '/panel/invitation?lang=en')
  const [credential, password] = guestView().screen.forms[0].fields
  assert.equal(credential.concealed, true)
  assert.equal(credential.value, proof)
  assert.equal(password.hint, 'Password limits')
  assert.equal(password.value, undefined)
  guestView().clearSecrets()
  assert.equal(credential.value, undefined)
})

test('security documents clear one-time material before a cached return and restore by GET', t => {
  const view = {
    key: 'setup-key', qr: 'setup-image', codes: ['recovery-code'],
    forms: [{ hidden: { proof: 'private' }, fields: [{ name: 'code', value: 'input' }] }],
  }
  let restored = ''
  const browser = new EventTarget()
  const globals = {
    window: browser,
    document: {
      getElementById: () => ({ textContent: JSON.stringify({ screen: 'security', view }), remove() {} }),
      querySelector: () => null,
    },
    location: { href: 'https://test.local/panel/security?lang=ru#section', hash: '', replace(url: string) { restored = url } },
  }
  Object.assign(globalThis, globals)
  t.after(() => { for (const key of Object.keys(globals)) Reflect.deleteProperty(globalThis, key) })
  initializeGuestDocument()
  const { screen, clearSecrets } = guestView()
  let focused = false, removed = 0
  const input = { value: 'private', defaultValue: 'private' }
  const root = {
    querySelector: () => ({ focus() { focused = true } }),
    querySelectorAll: (selector: string) => selector.includes('input') ? [input] : [{ replaceChildren() { removed++ } }],
  }
  const dispose = mountSecurityDocument(root as unknown as HTMLElement, clearSecrets)
  assert.equal(focused, true)
  browser.dispatchEvent(new Event('pageshow'))
  assert.equal(restored, '')
  assert.deepEqual(screen, view)
  browser.dispatchEvent(new Event('pagehide'))
  assert.equal(removed, 1)
  assert.deepEqual(input, { value: '', defaultValue: '' })
  assert.equal(screen.key, undefined)
  assert.equal(screen.qr, undefined)
  assert.deepEqual(screen.codes, [])
  assert.deepEqual(screen.forms[0].hidden, {})
  assert.equal(screen.forms[0].fields[0].value, undefined)
  const resume = Object.assign(new Event('pageshow'), { persisted: true })
  browser.dispatchEvent(resume)
  assert.equal(restored, 'https://test.local/panel/security?lang=ru')
  dispose()
  restored = ''
  browser.dispatchEvent(resume)
  browser.dispatchEvent(new Event('pagehide'))
  assert.equal(removed, 1)
  assert.equal(restored, '')
})
