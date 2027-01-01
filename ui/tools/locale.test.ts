import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import test from 'node:test'
import type { Router } from '@inertiajs/core'
import { createEditor } from '../src/shared/editor.ts'

import {
  currentLocale, ensureLocale, errorPageText, feedbackMessage, hostLabel, localized, localizedError, localizedTitle, normalizeLocaleTag, recordCount, registerMessages, translate,
} from '../src/shared/locale.ts'
import { richTextFormattingLabels } from '../src/shared/richTextFormattingLabels.ts'
import { russianMessages } from '../src/shared/locales/ru.ts'

test('Russian messages cover built-in client literals and monitor keys sent by Go', () => {
  const keys = new Set([
    'Service health', 'Service and background process checks.', 'Check', 'Checked at', 'Healthy', 'Skipped',
    'No health checks reported.', 'Permission templates', 'Resource editor', 'Team administrator',
    'Retry queued task', 'Schedule another attempt for this task?', 'Confirm action', 'The task has changed.',
    'The task has changed. Nothing was removed.', 'The operation could not be completed.',
    'Attempt history', 'Pending', 'Remove queued wake-up', 'No queues available.',
  ])
  for (const dir of ['shared', 'react', 'vue', 'datagrid']) {
    const root = new URL('../src/' + dir + '/', import.meta.url)
    for (const file of readdirSync(root, { recursive: true })) {
      // Guest pages receive a separate dictionary from the server with private document data.
      if (!/\.(tsx?|vue)$/.test(file) || /(^|\/)(examples\/|GuestPage\.)/.test(file)) continue
      const source = readFileSync(new URL(file, root), 'utf8')
      // Include simple conditional labels such as the password visibility toggle.
      for (const match of source.matchAll(/\bt\(\s*(?:[^'"()\n]+\?\s*)?(['"])([^'"\n]+)\1\s*(?::\s*(['"])([^'"\n]+)\3\s*)?[,)]/g)) {
        for (const key of [match[2], match[4]]) if (key && /[a-zA-Z]/.test(key)) keys.add(key)
      }
    }
  }
  assert.deepEqual(Array.from(keys).filter(key => !russianMessages[key]?.trim()), [])
})

test('a regional application label overrides built-in health text without changing its fallback', async () => {
  await ensureLocale('ru')
  registerMessages('ru-KZ', { Healthy: 'Исправно' })
  assert.equal(translate('ru-KZ', 'Healthy'), 'Исправно')
  assert.equal(translate('ru', 'Healthy'), 'В норме')
  assert.equal(translate('ru-KZ', 'Checked at'), 'Время проверки')
  assert.equal(translate('ru', 'Attempt history'), 'История попыток')
})

const key = 'Could not confirm the language change.'
const originalNotice = { type: 'error', title: 'Error', message: key } as const
const russianNotice = { type: 'error', title: 'Ошибка', message: 'Не удалось подтвердить изменение языка.' } as const
const syncWarning = { type: 'warning', title: 'Warning', message: 'Language saved. Could not update the panel.' } as const

test('language revisions reject a late response and preserve the document language', async t => {
  currentLocale.initialize({ reload() {} }, { locale: 'en', localeRevision: '0' })
  const documentElement = { lang: 'en' }
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { documentElement, querySelector: () => null },
  })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  let finish!: (response: Response) => void
  const delayed = new Promise<Response>(resolve => { finish = resolve })
  t.mock.method(globalThis, 'fetch', () => delayed)

  const write = currentLocale.save('/admin/locale', 'ru')
  currentLocale.receive({ locale: 'en', localeRevision: '2' })
  finish(Response.json({ locale: 'ru', localeRevision: '1' }))
  await write
  assert.equal(currentLocale.getState().language, 'en')
  assert.equal(documentElement.lang, 'en')

  currentLocale.receive({ locale: 'ru', localeRevision: '3', feedbackMessages: { [key]: russianNotice } })
  currentLocale.receive({ locale: 'en', localeRevision: '0' })
  assert.equal(documentElement.lang, 'ru')
})

test('language save reads its once prop even when a form keeps validation errors', async t => {
  const documentElement = { lang: 'en' }
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { documentElement, querySelector: () => null },
  })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  t.mock.method(globalThis, 'fetch', (_url: string, options: RequestInit) => {
    assert.equal(new Headers(options.headers).get('X-Flint-Feedback-Catalog'), 'inertia')
    return Promise.resolve(Response.json({ locale: 'ru', localeRevision: '5', syncWarning }))
  })
  const reload: Router['reload'] = options => {
    assert.deepEqual(options?.only, ['locale', 'localeRevision', 'feedbackMessages'])
    assert.equal(options?.preserveErrors, true)
    assert.equal(currentLocale.getState().language, 'en')
    options?.onStart?.({} as never)
    options?.onBeforeUpdate?.({
      props: { locale: 'ru', localeRevision: '5', feedbackMessages: { [key]: russianNotice } },
      onceProps: { 'flint.feedbackMessages.ru.5': { prop: 'feedbackMessages' } },
    } as never)
    options?.onError?.({ name: 'This field is required.' })
    options?.onFinish?.({} as never)
  }
  currentLocale.initialize({ reload }, { locale: 'en', localeRevision: '4', feedbackMessages: { [key]: originalNotice } })

  await currentLocale.save('/admin/locale', 'ru')
  assert.equal(documentElement.lang, 'ru')
  assert.equal(currentLocale.getState().revision, '5')
  assert.deepEqual(feedbackMessage(key), russianNotice)
  assert.equal(currentLocale.getState().error, '')
})

test('failed catalog refresh preserves the previous locale and reports a confirmed save', async t => {
  const documentElement = { lang: 'en' }
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { documentElement, querySelector: () => null },
  })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))
  const reload: Router['reload'] = options => {
    options?.onStart?.({} as never)
    assert.equal(options?.onHttpException?.({ status: 500 } as never), false)
    options?.onFinish?.({} as never)
  }
  currentLocale.initialize({ reload }, { locale: 'en', localeRevision: '6', feedbackMessages: { [key]: originalNotice } })
  t.mock.method(globalThis, 'fetch', () => Promise.resolve(Response.json({ locale: 'ru', localeRevision: '7', syncWarning })))

  await currentLocale.save('/admin/locale', 'ru')
  assert.equal(documentElement.lang, 'en')
  assert.equal(currentLocale.getState().revision, '6')
  assert.deepEqual(feedbackMessage(key), originalNotice)
  assert.equal(currentLocale.getState().error, syncWarning.message)

  currentLocale.receive({ locale: 'ru', localeRevision: '7', feedbackMessages: { [key]: russianNotice } })
  assert.equal(documentElement.lang, 'ru')
  assert.equal(currentLocale.getState().error, '')
})

test('coded validation errors change language without replacing host messages', async () => {
  await ensureLocale('ru')
  assert.equal(localizedError('en', 'Name is required.', 'field_required'), 'Name is required.')
  assert.equal(localizedError('ru', 'Name is required.', 'field_required'), 'Это поле обязательно.')
  assert.equal(localizedError('ru', 'This account is managed by the host.'), 'This account is managed by the host.')
})

test('queue action and pagination labels are translated in Russian', async () => {
  await ensureLocale('ru')
  assert.equal(translate('ru', 'Remove'), 'Удалить')
  assert.equal(translate('ru', 'Next page'), 'Следующая страница')
})

test('a built-in label cannot silently rename a host heading or shortcut', async () => {
  await ensureLocale('ru')
  const title = 'History'
  assert.equal(translate('ru-RU', title), 'История')
  assert.equal(localizedTitle('ru-RU', { title }), title)
  assert.equal(hostLabel('ru', title), title)
  registerMessages('ru-BY', { History: 'Лента событий' })
  assert.equal(localizedTitle('ru-BY', { title }), 'Лента событий')
  assert.equal(localizedTitle('ru-BY', { title, titles: { ru: 'Архив' } }), 'Архив')
  assert.equal(translate('ru-BY', 'Save'), 'Сохранить')
  assert.equal(hostLabel('ru-RU', title), title)
})

test('a translated initial title preserves the SDK fallback and explicit source-language labels', () => {
  registerMessages('en', { 'Order desk': 'My orders' })
  const page = { title: 'Заказы', sourceTitle: 'Order desk', titles: { ru: 'Заказы' } }
  assert.equal(localizedTitle('en', page), 'My orders')
  assert.equal(localizedTitle('en', { ...page, titles: { en: 'Order desk' } }), 'Order desk')
  assert.equal(localizedTitle('ru', page), 'Заказы')
})

test('registerMessages supports custom locales, regional fallback, and overrides', () => {
  registerMessages('de', {
    Save: 'Speichern',
    'This field is required.': 'Dieses Feld ist erforderlich.',
    'recordCount.one': '{count} Eintrag',
    'recordCount.other': '{count} Einträge',
    'Insert table': 'Tabelle einfügen',
    'Role preview': 'Rollenvorschau',
  })
  registerMessages('pt', { Save: 'Guardar' })
  registerMessages('pt-BR', { Save: 'Salvar' })

  assert.equal(translate('de', 'Save'), 'Speichern')
  assert.equal(translate('de-AT', 'Save'), 'Speichern')
  assert.equal(translate('pt-BR', 'Save'), 'Salvar')
  assert.equal(translate('pt-PT', 'Save'), 'Guardar')
  assert.equal(localized('de-AT', 'Default', { de: 'Deutsch' }), 'Deutsch')
  assert.equal(localizedError('de', 'Name is required.', 'field_required'), 'Dieses Feld ist erforderlich.')
  assert.equal(localizedError('de', 'Custom host message.'), 'Custom host message.')
  assert.equal(recordCount('de', 1), '1 Eintrag')
  assert.equal(recordCount('de', 5), '5 Einträge')
  assert.equal(recordCount('en', 1), '1 record')
  assert.equal(recordCount('ru', 2), '2 записи')
  assert.deepEqual([1, 2, 5, 11, 21].map(n => recordCount('ru-RU', n)),
    ['1 запись', '2 записи', '5 записей', '11 записей', '21 запись'])
  assert.equal(richTextFormattingLabels('de').table.insert, 'Tabelle einfügen')
  assert.equal(translate('de', 'Role preview'), 'Rollenvorschau')
  assert.equal(normalizeLocaleTag(' pt-BR '), 'pt-BR')
  assert.equal(normalizeLocaleTag('bad locale!'), undefined)
  assert.throws(() => registerMessages('bad locale!', { Save: 'x' }))
})

test('currentLocale supports custom locales, server localeMessages, and rtl dir', async t => {
  const documentElement = { lang: 'en', dir: 'ltr' }
  Object.defineProperty(globalThis, 'document', {
    configurable: true,
    value: { documentElement, querySelector: () => null },
  })
  t.after(() => Reflect.deleteProperty(globalThis, 'document'))

  const locales = [
    { code: 'en', label: 'English', shortLabel: 'EN', dir: 'ltr' as const },
    { code: 'ar', label: 'العربية', shortLabel: 'AR', dir: 'rtl' as const },
  ]
  const arNotice = { type: 'error', title: 'خطأ', message: 'تعذر تأكيد تغيير اللغة.' } as const
  const reload: Router['reload'] = options => {
    assert.deepEqual(options?.only, ['locale', 'localeRevision', 'feedbackMessages', 'localeMessages'])
    options?.onStart?.({} as never)
    options?.onBeforeUpdate?.({
      props: {
        locale: 'ar',
        localeRevision: '9',
        locales,
        localeMessages: { Save: 'حفظ' },
        feedbackMessages: { [key]: arNotice },
      },
      onceProps: {
        'flint.feedbackMessages.ar.9': { prop: 'feedbackMessages' },
        'flint.localeMessages.ar.9': { prop: 'localeMessages' },
      },
    } as never)
    options?.onFinish?.({} as never)
  }
  currentLocale.initialize({ reload }, {
    locale: 'en',
    localeRevision: '8',
    locales,
    localeMessages: {},
    feedbackMessages: { [key]: originalNotice },
  })
  t.mock.method(globalThis, 'fetch', () => Promise.resolve(Response.json({ locale: 'ar', localeRevision: '9', syncWarning })))

  await currentLocale.save('/admin/locale', 'ar')
  assert.equal(currentLocale.getState().language, 'ar')
  assert.equal(documentElement.lang, 'ar')
  assert.equal(documentElement.dir, 'rtl')
  assert.equal(translate('ar', 'Save'), 'حفظ')
})

test('a server snapshot replaces only its own strings and preserves SDK registrations', () => {
  const locale = 'ru-KZ'
  registerMessages('ru', { 'SDK fallback': 'Расширение' })
  registerMessages(locale, { Status: 'SDK', 'SDK only': 'Первый' })
  const messages = { Status: 'Статус', 'Server only': 'Сервер', Save: 'Save' }
  currentLocale.initialize({ reload() {} }, {
    locale, localeRevision: '10', feedbackMessages: { [key]: russianNotice }, localeMessages: messages,
  })
  assert.equal(translate(locale, 'Status'), 'Статус')
  assert.equal(translate(locale, 'SDK fallback'), 'Расширение')
  assert.equal(translate(locale, 'Save'), 'Save')
  assert.equal(hostLabel(locale, 'Status', { ru: 'Этап заказа' }), 'Этап заказа')
  assert.equal(hostLabel('RU-KZ', 'Status', { ru: 'Этап заказа' }), 'Этап заказа')
  assert.equal(hostLabel(locale, 'Status', { ru: 'Этап заказа', 'ru-KZ': 'Status' }), 'Status')

  registerMessages(locale, { Status: 'После запуска', 'SDK only': 'Второй' })
  registerMessages(locale, { 'SDK only': 'Третий' })
  assert.equal(translate(locale, 'Status'), 'После запуска')
  assert.equal(messages.Status, 'Статус')
  currentLocale.receive({
    locale: 'en', localeRevision: '11', feedbackMessages: { [key]: originalNotice },
    localeMessages: { 'Server only': 'English snapshot', 'This field is required.': 'Required by the panel' },
  })
  assert.equal(translate(locale, 'Server only'), 'Server only')
  assert.equal(localizedError('en', 'Name is required.', 'field_required'), 'Required by the panel')
  currentLocale.receive({ locale, localeRevision: '12', feedbackMessages: { [key]: russianNotice }, localeMessages: {} })
  assert.equal(translate(locale, 'Server only'), 'Server only')
  assert.equal(translate(locale, 'Status'), 'После запуска')
  assert.equal(translate(locale, 'SDK only'), 'Третий')
  assert.equal(translate('en', 'Server only'), 'Server only')
  assert.equal(localizedError('en', 'Name is required.', 'field_required'), 'Name is required.')
})

test('a partial or cancelled Inertia update never commits a mixed pair of catalogs', async t => {
  const initial = {
    locale: 'en', localeRevision: '13', feedbackMessages: { [key]: originalNotice }, localeMessages: { Save: 'Keep' },
  }
  const next = {
    locale: 'ru', localeRevision: '14', feedbackMessages: { [key]: russianNotice }, localeMessages: { Save: 'Записать' },
  }
  const feedback = { 'flint.feedbackMessages.ru.14': { prop: 'feedbackMessages' } }
  const messages = { 'flint.localeMessages.ru.14': { prop: 'localeMessages' } }
  const complete = { ...feedback, ...messages }
  const events = new Map<string, (event: unknown) => void>()
  const on = (name: string, handler: (event: unknown) => void) => {
    events.set(name, handler)
    return () => events.delete(name)
  }
  let page: { props: object, onceProps: object }
  let visit: { cancelled?: boolean, interrupted?: boolean }
  const reload: Router['reload'] = options => {
    assert.deepEqual(options?.only, ['locale', 'localeRevision', 'feedbackMessages', 'localeMessages'])
    assert.equal(options?.preserveErrors, true)
    options?.onStart?.({} as never)
    options?.onBeforeUpdate?.(page as never)
    events.get('success')?.({ detail: { page } })
    options?.onFinish?.(visit as never)
  }
  currentLocale.initialize({ reload, on: on as Router['on'] }, initial)
  t.mock.method(globalThis, 'fetch', () => Promise.resolve(Response.json({ locale: 'ru', localeRevision: '14', syncWarning })))
  for (const [props, onceProps, outcome] of [
    [{ ...next, localeMessages: initial.localeMessages }, { ...feedback, 'flint.localeMessages.en.13': { prop: 'localeMessages' } }, {}],
    [next, { ...messages, 'flint.feedbackMessages.ru.13': { prop: 'feedbackMessages' } }, {}],
    [next, { ...feedback, 'flint.localeMessages.ru.14': { prop: 'feedbackMessages' } }, {}],
    [{ ...next, localeMessages: undefined }, complete, {}],
    [{ ...next, feedbackMessages: undefined }, complete, {}],
    [next, complete, { cancelled: true }],
    [next, complete, { interrupted: true }],
  ] as const) {
    page = { props, onceProps }
    visit = outcome
    await currentLocale.save('/admin/locale', 'ru')
    assert.equal(currentLocale.getState().error, syncWarning.message)
    assert.equal(currentLocale.getState().revision, '13')
    assert.equal(currentLocale.getState().language, 'en')
    assert.equal(translate('en', 'Save'), 'Keep')
    assert.deepEqual(feedbackMessage(key), originalNotice)
  }
  page = { props: next, onceProps: complete }
  visit = {}
  await currentLocale.save('/admin/locale', 'ru')
  assert.equal(currentLocale.getState().error, '')
  assert.equal(currentLocale.getState().revision, '14')
  assert.equal(translate('ru', 'Save'), 'Записать')
  assert.deepEqual(feedbackMessage(key), russianNotice)
  events.get('navigate')!({ detail: { page: {
    props: { ...initial, localeRevision: '15' },
    onceProps: { 'flint.feedbackMessages.en.15': { prop: 'feedbackMessages' } },
  } } })
  assert.equal(currentLocale.getState().revision, '14')
  events.get('success')!({ detail: { page: {
    props: { ...initial, localeRevision: '15' },
    onceProps: {
      'flint.feedbackMessages.en.15': { prop: 'feedbackMessages' },
      'flint.localeMessages.en.15': { prop: 'localeMessages' },
    },
  } } })
  events.get('navigate')!({ detail: { page: { ...page } } })
  assert.equal(currentLocale.getState().revision, '15')
  assert.equal(translate('en', 'Save'), 'Keep')
  assert.deepEqual(feedbackMessage(key), originalNotice)
})

test('Inertia partial reloads cannot reuse retained Once keys to combine two snapshots', () => {
  const events = new Map<string, (event: unknown) => void>()
  const on = (name: string, handler: (event: unknown) => void) => {
    events.set(name, handler)
    return () => events.delete(name)
  }
  const initial = {
    locale: 'en', localeRevision: '3', feedbackMessages: { [key]: originalNotice }, localeMessages: { Save: 'Keep' },
  }
  const next = {
    locale: 'ru', localeRevision: '4', feedbackMessages: { [key]: russianNotice }, localeMessages: { Save: 'Записать' },
  }
  const fields = ['feedbackMessages', 'localeMessages'] as const
  const markers = (suffix: string) => Object.fromEntries(fields.map(prop => ['flint.' + prop + suffix, { prop }]))
  const once = markers('.en.3')
  let accumulated = { ...once }
  let page = initial
  function reload(only: string[], incoming: object, incomingOnce: object) {
    const visit = { id: 'one', only, except: [] }
    events.get('start')?.({ detail: { visit } })
    // Inertia merges each of these objects independently before success.
    page = { ...page, ...incoming }
    Object.assign(accumulated, incomingOnce)
    const merged = { props: page, onceProps: { ...accumulated, 'host.once': { prop: 'host' } } }
    events.get('beforeUpdate')!({ detail: { page: merged } })
    accumulated = { ...merged.onceProps }
    events.get('success')!({ detail: { visitId: visit.id, page: merged } })
    events.get('finish')?.({ detail: { visit } })
    assert.deepEqual(merged.onceProps['host.once'], { prop: 'host' })
    return merged.onceProps
  }
  currentLocale.initialize({ reload() {}, on: on as Router['on'] }, initial, once)
  for (const prop of fields) {
    for (const revision of ['4', '3', '03', '2']) {
      const retained = reload([prop], { [prop]: next[prop] }, { ['flint.' + prop + '.ru.' + revision]: { prop } })
      assert.equal(Object.keys(retained).some(k => k.startsWith('flint.' + prop + '.')), false)
      assert.equal(currentLocale.getState().revision, '3')
      assert.equal(translate('en', 'Save'), 'Keep')
      assert.deepEqual(feedbackMessage(key), originalNotice)
    }
  }
  // Neither individual dictionary may commit a new revision.
  reload(['locale', 'localeRevision'], { locale: 'ru', localeRevision: '4' }, {})
  assert.equal(currentLocale.getState().language, 'en')
  assert.deepEqual(feedbackMessage(key), originalNotice)
  // While another tab advances to en.5, this page still claims ru.4.
  // History navigation has no visit ID to identify the partial responses.
  reload(['locale', 'localeRevision', 'feedbackMessages'], {
    locale: 'ru', localeRevision: '4', feedbackMessages: next.feedbackMessages,
  }, { 'flint.feedbackMessages.ru.4': { prop: 'feedbackMessages' } })
  reload(['localeMessages'], { localeMessages: next.localeMessages }, { 'flint.localeMessages.ru.4': { prop: 'localeMessages' } })
  reload(['feedbackMessages'], { feedbackMessages: initial.feedbackMessages }, { 'flint.feedbackMessages.en.5': { prop: 'feedbackMessages' } })
  events.get('navigate')!({ detail: { page: structuredClone({ props: page, onceProps: accumulated }) } })
  assert.equal(currentLocale.getState().revision, '3')
  assert.equal(translate('en', 'Save'), 'Keep')
  for (const revision of ['2', '03']) {
    reload([], { ...next, locale: 'en', localeRevision: revision }, markers('.en.' + revision))
    assert.equal(currentLocale.getState().revision, '3')
    assert.equal(translate('en', 'Save'), 'Keep')
    assert.deepEqual(feedbackMessage(key), originalNotice)
  }
  const updated = reload(['locale', 'localeRevision', ...fields], next, markers('.ru.4'))
  assert.deepEqual(updated, { ...markers('.ru.4'), 'host.once': { prop: 'host' } })
  assert.equal(currentLocale.getState().language, 'ru')
  assert.equal(translate('ru', 'Save'), 'Записать')
  assert.deepEqual(feedbackMessage(key), russianNotice)
  reload([], { ...initial, localeRevision: '5' }, markers('.en.5'))
  assert.equal(currentLocale.getState().revision, '5')
  assert.equal(translate('en', 'Save'), 'Keep')
  assert.deepEqual(feedbackMessage(key), originalNotice)
})

for (const field of ['localeMessages', 'feedbackMessages'] as const) {
  for (const filter of ['only', 'except'] as const) {
    test(`nested ${filter} on ${field} cannot seed the next full Inertia visit with stale translations`, () => {
      const events = new Map<string, (event: unknown) => void>()
      const on = (name: string, handler: (event: unknown) => void) => {
        events.set(name, handler)
        return () => events.delete(name)
      }
      const initial = {
        locale: 'en', localeRevision: '3', localeMessages: { Save: 'Keep', Cancel: 'Drop it' },
        feedbackMessages: { save: originalNotice, cancel: originalNotice },
      }
      // The new catalog intentionally lacks the old Cancel override.
      const next = {
        locale: 'ru', localeRevision: '4', localeMessages: { Save: 'Записать' },
        feedbackMessages: { save: russianNotice },
      }
      const fields = ['localeMessages', 'feedbackMessages'] as const
      const markers = (suffix: string) => Object.fromEntries(fields.map(prop => ['flint.' + prop + suffix, { prop }]))
      const previous = markers('.en.3')
      const fresh = markers('.ru.4')
      currentLocale.initialize({ reload() {}, on: on as Router['on'] }, initial, previous)
      const other = field === 'localeMessages' ? 'feedbackMessages' : 'localeMessages'
      const visit = {
        id: 'nested',
        only: filter === 'only' ? ['locale', 'localeRevision', other, field + (field === 'localeMessages' ? '.Save' : '.save')] : [],
        except: filter === 'except' ? [field + (field === 'localeMessages' ? '.Cancel' : '.cancel')] : [],
      }
      events.get('start')!({ detail: { visit } })
      // A dotted path makes Inertia deep-merge this prop even if the server sent it whole.
      const page = {
        props: { ...next, [field]: { ...initial[field], ...next[field] } },
        onceProps: { ...previous, ...fresh, 'host.once': { prop: 'host' } },
      }
      events.get('beforeUpdate')!({ detail: { page } })
      const cached = structuredClone(page)
      events.get('success')!({ detail: { page, visitId: visit.id } })
      events.get('finish')!({ detail: { visit } })
      events.get('navigate')!({ detail: { page } })
      assert.equal(currentLocale.getState().revision, '3')
      assert.equal(translate('en', 'Cancel'), 'Drop it')
      assert.deepEqual(feedbackMessage('cancel'), originalNotice)
      assert.deepEqual(cached.onceProps['host.once'], { prop: 'host' })

      // On a full visit, the server omits every value the browser advertised as loaded.
      const full = { id: 'full', only: [], except: [] }
      events.get('start')!({ detail: { visit: full } })
      const props = { ...next }
      for (const [marker, { prop }] of Object.entries(fresh)) {
        if (Object.hasOwn(cached.onceProps, marker)) Object.assign(props, { [prop]: cached.props[prop] })
      }
      const complete = { props, onceProps: fresh }
      events.get('beforeUpdate')!({ detail: { page: complete } })
      events.get('navigate')!({ detail: { page: complete, visitId: full.id } })
      events.get('finish')!({ detail: { visit: full } })
      assert.equal(currentLocale.getState().revision, '4')
      assert.equal(translate('ru', 'Save'), 'Записать')
      assert.notEqual(translate('ru', 'Cancel'), 'Drop it')
      assert.deepEqual(feedbackMessage('save'), russianNotice)
      assert.equal(feedbackMessage('cancel'), undefined)
      assert.equal(Object.hasOwn(cached.onceProps, 'flint.' + field + '.ru.4'), false)
      assert.deepEqual(complete.onceProps, markers('.ru.4'))
    })
  }
}

test('a concurrent nested reload does not block a complete Inertia response with preserved errors', () => {
  const events = new Map<string, (event: unknown) => void>()
  const on = (name: string, handler: (event: unknown) => void) => {
    events.set(name, handler)
    return () => events.delete(name)
  }
  currentLocale.initialize({ reload() {}, on: on as Router['on'] }, {
    locale: 'en', localeRevision: '3', feedbackMessages: {}, localeMessages: { Cancel: 'Drop it' },
  })
  const nested = { id: 'nested', except: ['localeMessages.Cancel'] }
  const full = { id: 'full', except: ['resource.title'] }
  events.get('start')!({ detail: { visit: nested } })
  events.get('start')!({ detail: { visit: full } })
  const page = {
    props: { locale: 'ru', localeRevision: '4', feedbackMessages: { [key]: russianNotice }, localeMessages: { Save: 'Записать' } },
    onceProps: {
      'flint.localeMessages.ru.4': { prop: 'localeMessages' },
      'flint.feedbackMessages.ru.4': { prop: 'feedbackMessages' },
    },
  }
  events.get('beforeUpdate')!({ detail: { page } })
  events.get('error')!({ detail: { page, visitId: full.id } })
  events.get('finish')!({ detail: { visit: full } })
  events.get('finish')!({ detail: { visit: { ...nested, cancelled: true } } })
  assert.equal(currentLocale.getState().revision, '4')
  assert.equal(translate('ru', 'Save'), 'Записать')
  assert.deepEqual(feedbackMessage(key), russianNotice)
})

test('switching with an invalid draft updates error copy but resubmits the original record revision', async t => {
  const resource = { key: 'orders', title: 'Orders', url: '/admin/orders', fields: [], canCreate: false }
  const editor = createEditor({
    resource, mode: 'edit', submitUrl: resource.url + '/1',
    record: { id: '1', revision: '73', values: { name: 'Saved', note: '' } },
  }, () => assert.fail('Unexpected editor navigation'))
  const requests: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (url === '/admin/locale') return Response.json({ locale: 'ru', localeRevision: '17', syncWarning })
    requests.push(JSON.parse(String(init.body)))
    return Response.json({
      errors: { name: 'This field is required.' }, errorCodes: { name: 'field_required' },
    }, { status: 422 })
  })
  const reload: Router['reload'] = options => {
    assert.equal(options?.preserveErrors, true)
    assert.ok(!options?.only?.includes('record'))
    options?.onStart?.({} as never)
    options?.onBeforeUpdate?.({
      props: {
        locale: 'ru', localeRevision: '17', feedbackMessages: { [key]: russianNotice },
        localeMessages: { 'This field is required.': 'Укажите значение.' },
        errors: editor.getState().errors,
      },
      onceProps: {
        'flint.feedbackMessages.ru.17': { prop: 'feedbackMessages' },
        'flint.localeMessages.ru.17': { prop: 'localeMessages' },
      },
    } as never)
    options?.onError?.(editor.getState().errors)
    options?.onFinish?.({} as never)
  }
  currentLocale.initialize({ reload }, {
    locale: 'en', localeRevision: '16', feedbackMessages: { [key]: originalNotice }, localeMessages: {},
  })
  editor.set('name', '')
  editor.set('note', 'Unsaved')
  await editor.submit('save')
  const error = () => localizedError(currentLocale.getState().language, editor.getState().errors.name, editor.getState().errorCodes.name)
  assert.equal(error(), 'This field is required.')
  await currentLocale.save('/admin/locale', 'ru')
  assert.equal(error(), 'Укажите значение.')
  assert.equal(editor.getState().values.note, 'Unsaved')
  editor.set('name', 'Updated')
  await editor.submit('save')
  assert.deepEqual(requests, [
    { revision: '73', values: { name: '', note: 'Unsaved' } },
    { revision: '73', values: { name: 'Updated', note: 'Unsaved' } },
  ])
})

test('pre-admission error pages keep their small vocabulary local to the screen', async () => {
  await ensureLocale('ru')
  const message = 'Access denied.'
  for (const props of [{ status: 403, localeRevision: '0' }, { error: { status: 503 } }]) {
    const failure = { ...props, locale: 'ru', localeMessages: { [message]: 'Вход ограничен.' } }
    currentLocale.initialize({ reload() {} }, failure)
    assert.equal(errorPageText(failure, 'en', message), 'Вход ограничен.')
    assert.notEqual(translate('ru', message), 'Вход ограничен.')
    currentLocale.receive({
      locale: 'en', localeRevision: '0', feedbackMessages: { [key]: originalNotice }, localeMessages: { [message]: 'Restricted' },
    })
    assert.equal(translate('en', message), 'Restricted')
    assert.equal(errorPageText(failure, 'en', message), 'Вход ограничен.')
    assert.equal(translate('en', message), 'Restricted')
  }
})

test('boot requires both Once keys when the server provides a second dictionary', () => {
  const props = {
    locale: 'fr', localeRevision: '18', feedbackMessages: { [key]: originalNotice }, localeMessages: { Save: 'Enregistrer' },
  }
  const feedback = { 'flint.feedbackMessages.fr.18': { prop: 'feedbackMessages' } }
  const complete = { ...feedback, 'flint.localeMessages.fr.18': { prop: 'localeMessages' } }
  currentLocale.initialize({ reload() {} }, props, complete)
  assert.equal(translate('fr', 'Save'), 'Enregistrer')
  assert.deepEqual(feedbackMessage(key), originalNotice)
  currentLocale.initialize({ reload() {} }, props, feedback)
  assert.equal(translate('fr', 'Save'), 'Save')
  assert.equal(feedbackMessage(key), undefined)
  currentLocale.initialize({ reload() {} }, { ...props, localeMessages: undefined }, complete)
  assert.equal(feedbackMessage(key), undefined)
})
