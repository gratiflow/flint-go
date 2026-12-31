import assert from 'node:assert/strict'
import test from 'node:test'
import type { Router } from '@inertiajs/core'

test('a cold English client loads Russian for an SSO error without switching the panel', { timeout: 3000 }, async t => {
  // The fast suite shares a process with tests that preload Russian.
  const url = new URL('../src/shared/locale.ts?cold-sso', import.meta.url)
  const { currentLocale, errorPageText, translate }: typeof import('../src/shared/locale.ts') = await import(url.href)
  const events = new Map<string, (event: unknown) => void>()
  const on = (name: string, handler: (event: unknown) => void) => {
    events.set(name, handler)
    return () => events.delete(name)
  }
  const initial = { locale: 'en', localeRevision: '3', feedbackMessages: {}, localeMessages: { Retry: 'Try once more' } }
  currentLocale.initialize({ reload() {}, on: on as Router['on'] }, initial)
  const props = { locale: 'ru', error: { status: 503, loginUrl: '/login' }, localeMessages: { 'Sign in again': 'Повторный вход' } }
  const title = 'We could not verify your SSO session.'
  const render = () => errorPageText(props, currentLocale.getState().language, title)
  assert.equal(render(), title)
  const rendered = Promise.withResolvers<string>()
  t.after(currentLocale.subscribe(() => rendered.resolve(render())))
  events.get('navigate')!({ detail: { page: { component: 'Flint/Error', props } } })
  assert.equal(await rendered.promise, 'Не удалось проверить вашу сессию SSO.')
  assert.equal(errorPageText(props, 'en', 'Sign in again'), 'Повторный вход')
  assert.equal(errorPageText({ locale: 'ru', status: 403, localeRevision: '0' }, 'en', 'Access denied.'), 'Доступ запрещён.')
  assert.equal(currentLocale.getState().language, 'en')
  assert.equal(currentLocale.getState().revision, '3')
  assert.equal(translate('en', 'Retry'), 'Try once more')
})
