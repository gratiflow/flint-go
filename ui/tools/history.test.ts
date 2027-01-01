import { ensureLocale } from '../src/shared/locale.ts'
import assert from 'node:assert/strict'
import test from 'node:test'
import {
  auditFilterError, auditInvalidField, auditPeriod, secondaryAuditFilter, auditGrid, auditSuggestions, createHistory, createViewReporter,
  eventActor, eventTitle, versionLabel, type HistoryLoader, type HistoryPage,
} from '../src/shared/history.ts'
import { display } from '../src/shared/list.ts'
import { deskHistory } from '../../examples/starter/web/testdata/consumer/pages/actionDesk.ts'

const url = '/office/products/12/history'
const first = {
  id: '9007199254740993', revision: '1', version: true, kind: 'record.created',
  actor: 'customer/7', source: 'api', createdAt: '2026-02-04T08:00:00Z',
}
const second = { ...first, id: '9007199254741002', revision: '2', kind: 'record.updated' }
const attached = { ...first, id: '9007199254741000', kind: 'relation.attached', version: false }
const page = { entries: [second, attached, first], revision: '2', compareUrl: url + '/diff', restoreUrl: url + '/restore' }
const price = { key: 'price', label: 'Price', before: '2', after: '1' }

await ensureLocale('ru')

test('desks resolve the selected timeline from the latest authorized rows only', () => {
  const row = { id: '1', revision: '2', state: 'inbox' }
  const allowed = { ...row, historyUrl: '/panel/tickets/1/history' }
  const other = { ...row, id: '2' }
  assert.deepEqual(deskHistory([allowed, other], '1'), { options: [allowed], url: allowed.historyUrl })
  assert.equal(deskHistory([allowed, other], '2').url, undefined)
  assert.deepEqual(deskHistory([row, other], '1'), { options: [], url: undefined })
  assert.equal(deskHistory([], '1').url, undefined)
})

test('reporting views is opt-in and runs once per opening even on failure', async t => {
  const report = createViewReporter()
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    requests.push(url)
    assert.equal(init.method, 'POST')
    assert.equal(init.body, '{}')
    throw new Error('unavailable')
  })
  const row = { id: '8', historyViewUrl: '/office/products/8/view' }
  report({ id: '7' })
  report(row)
  report({ ...row })
  report(null)
  report(row)
  await Promise.resolve()
  assert.deepEqual(requests, [row.historyViewUrl, row.historyViewUrl])
})

test('history is lazy, preserves exact IDs across cursor pages, and compares versions only', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
    requests.push(target)
    assert.equal(init.cache, 'no-store')
    if (target === url) return Response.json({ ...page, entries: [second, attached], next: 'batch+2' })
    if (target === url + '?cursor=batch%2B2') return Response.json({ ...page, entries: [first] })
    return Response.json({ changes: [price] })
  })
  const reader = createHistory(url, () => assert.fail())
  assert.deepEqual(requests, [])
  await reader.load()
  assert.equal(reader.getState().from, '')
  assert.equal(reader.getState().to, second.id)
  await reader.load(reader.getState().page?.next)
  assert.deepEqual(reader.getState().page?.entries, page.entries)
  assert.equal(reader.getState().from, first.id)
  await reader.compare()
  assert.deepEqual(reader.getState().comparison, [price])
  reader.select('to', first.id)
  assert.equal(reader.getState().comparison, undefined)
  await reader.compare()
  assert.deepEqual(requests, [url, url + '?cursor=batch%2B2', page.compareUrl + '?from=' + first.id + '&to=' + second.id])
})

test('loading older entries retains checked fields only for an unchanged restoration target', async t => {
  let current = page
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    if (target.startsWith(page.restoreUrl)) return Response.json({ revision: '2', changes: [price] })
    return Response.json(target === url ? current : { ...current, entries: [] })
  })
  const reader = createHistory(url, () => assert.fail())
  for (const changed of [{ ...page, revision: '3' }, { ...page, restoreUrl: '' }]) {
    current = page
    await reader.load()
    await reader.preview(first.id)
    reader.toggle('price')
    await reader.load('older')
    assert.deepEqual(reader.getState().preview?.fields, ['price'])
    current = changed
    await reader.load('oldest')
    assert.equal(reader.getState().preview, undefined)
  }
})

test('disposal and a more recent request prevent an old response from revealing stale data', async t => {
  const requests: { source: PromiseWithResolvers<Response>, signal: AbortSignal }[] = []
  t.mock.method(globalThis, 'fetch', (_target: string, init: RequestInit) => {
    const source = Promise.withResolvers<Response>()
    requests.push({ source, signal: init.signal! })
    return source.promise
  })
  const reader = createHistory(url, () => assert.fail())
  const stop = reader.subscribe(() => {})
  const stale = reader.load()
  const fresh = reader.load()
  assert.ok(requests[0].signal.aborted)
  requests[1].source.resolve(Response.json(page))
  await fresh
  const preview = reader.preview(first.id)
  requests[2].source.resolve(new Response(null, { status: 403 }))
  await preview
  assert.equal(reader.getState().page, undefined)
  requests[0].source.resolve(Response.json(page))
  await stale
  assert.equal(reader.getState().page, undefined)
  const reload = reader.load()
  stop()
  assert.ok(requests[3].signal.aborted)
  requests[3].source.resolve(Response.json(page))
  await reload
  assert.equal(reader.getState().page, undefined)
})

test('a read-only timeline can be compared, but never advertises or submits a restoration', async t => {
  const reader = createHistory(url, () => assert.fail())
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    return Response.json(target === url ? { ...page, restoreUrl: undefined } : { changes: [price] })
  })
  await reader.load()
  await reader.compare()
  assert.deepEqual(reader.getState().comparison, [price])
  await reader.preview(first.id)
  reader.toggle('price')
  await reader.restore()
  assert.equal(reader.getState().preview, undefined)
  reader.getState().preview = { version: first.id, revision: '2', changes: [price], fields: ['price'] }
  await reader.restore()
  assert.deepEqual(requests, [url, page.compareUrl + '?from=' + first.id + '&to=' + second.id])
})

test('omitting onRefresh strips even an offered restore URL and keeps paging and comparison', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    if (target === url) return Response.json({ ...page, entries: [second], next: 'older' })
    if (target === url + '?cursor=older') return Response.json({ ...page, entries: [first] })
    return Response.json({ changes: [price], revision: '2' })
  })
  const reader = createHistory(url)
  await reader.load()
  assert.equal(reader.getState().page?.restoreUrl, undefined)
  await reader.load(reader.getState().page?.next)
  assert.equal(reader.getState().page?.restoreUrl, undefined)
  await reader.compare()
  assert.deepEqual(reader.getState().comparison, [price])
  // A stale or forged projection alone cannot grant controller access.
  reader.getState().page!.restoreUrl = page.restoreUrl
  await reader.preview(first.id)
  reader.toggle('price')
  await reader.restore()
  assert.equal(reader.getState().preview, undefined)
  reader.getState().preview = { version: first.id, revision: '2', changes: [price], fields: ['price'] }
  await reader.restore()
  assert.deepEqual(requests, [url, url + '?cursor=older', page.compareUrl + '?from=' + first.id + '&to=' + second.id])
})

test('a partial event or a cleared selection offers no restore target even with refresh enabled', async t => {
  const targets: string[] = []
  t.mock.method(globalThis, 'fetch', (target: string) => {
    targets.push(target)
    if (target === url) return Response.json(page)
    return Response.json({ changes: [price], revision: '2' })
  })
  const onRefresh = () => assert.fail()
  const reader = createHistory(url, onRefresh)
  await reader.load()
  await reader.preview(attached.id)
  assert.equal(reader.getState().preview, undefined)
  await reader.preview(first.id)
  reader.toggle('price')
  assert.deepEqual(reader.getState().preview?.fields, ['price'])
  reader.sync({ url: '', onRefresh })
  assert.deepEqual(reader.getState(), { busy: false, writing: false, from: '', to: '' })
  await reader.restore()
  await reader.load()
  assert.deepEqual(targets, [url, page.restoreUrl + '?version=' + first.id])
})

test('a loader can serve a standalone timeline and a remount cancels the abandoned read', async t => {
  const requests: string[] = []
  t.mock.method(globalThis, 'fetch', (target: string) => { requests.push(target) })
  const late = Promise.withResolvers<HistoryPage>()
  const calls: { url: string, cursor: string, signal: AbortSignal }[] = []
  const load: HistoryLoader = async (url, cursor, signal) => {
    calls.push({ url, cursor, signal })
    if (calls.length === 1) return late.promise
    return cursor ? { entries: [first] } : { entries: [second], next: 'older' }
  }
  const reader = createHistory(url, undefined, load)
  const unsubscribe = reader.subscribe(() => {})
  const abandoned = reader.sync({ url, load })
  reader.dispose()
  unsubscribe()
  const close = reader.subscribe(() => {})
  await reader.sync({ url, load })
  assert.ok(calls[0].signal.aborted)
  await reader.load(reader.getState().page?.next)
  late.reject(new Error('late failure'))
  await abandoned
  assert.deepEqual(calls.map(call => [call.url, call.cursor]), [[url, ''], [url, ''], [url, 'older']])
  assert.deepEqual(reader.getState().page?.entries, [second, first])
  assert.equal(reader.getState().error, undefined)
  await reader.sync({ url, load: async () => ({ entries: [] }) })
  assert.deepEqual(reader.getState().page?.entries, [])
  close()
  assert.equal(reader.getState().page, undefined)
  assert.deepEqual(requests, [])
})

for (const action of ['sync', 'clear', 'cursor', 'compare', 'preview', 'dispose']) {
  test(`history keeps a reentrant record and its access together during ${action}`, async t => {
    const calls: string[] = []
    const onRefresh = () => { calls.push('refresh C') }
    const load: HistoryLoader = async (target, cursor, signal) => {
      calls.push(target + cursor)
      if (target === '/a') signal.addEventListener('abort', () => {
        void reader.sync({ url: '/c', load, onRefresh })
      }, { once: true })
      return { ...page, revision: target, restoreUrl: target + '/restore' }
    }
    t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
      calls.push((init.method ?? 'GET') + ' ' + target)
      if (init.method === 'POST') return Response.json({ ok: true })
      return Response.json({ changes: [price], revision: '/c' })
    })
    const reader = createHistory('/a', () => assert.fail(), load)
    await reader.load()
    if (action === 'dispose') {
      reader.dispose()
      await Promise.resolve()
      assert.deepEqual(calls, ['/a'])
      assert.equal(reader.getState().page, undefined)
      await reader.sync({ url: '/b', load })
      assert.equal(reader.getState().page?.restoreUrl, undefined)
      return
    }
    if (action === 'cursor') await reader.load('older')
    else if (action === 'compare') await reader.compare()
    else if (action === 'preview') await reader.preview(first.id)
    else await reader.sync({ url: action === 'clear' ? '' : '/b', load })
    await Promise.resolve()
    await reader.preview(first.id)
    reader.toggle('price')
    await reader.restore()
    assert.deepEqual(calls, ['/a', '/c', 'GET /c/restore?version=' + first.id, 'POST /c/restore', 'refresh C', '/c'])
    assert.equal(reader.getState().page?.revision, '/c')
    await reader.sync({ url: '/b', load })
    assert.equal(reader.getState().page?.restoreUrl, undefined)
    await reader.preview(first.id)
    assert.equal(calls.at(-1), '/b')
  })
}

for (const operation of ['head', 'cursor', 'compare', 'preview']) {
  test('a URL change retires a late ' + operation + ' and clears every selection before the new reply', async t => {
    const next = '/office/products/13/history'
    const old = Promise.withResolvers<Response>()
    const fresh = Promise.withResolvers<Response>()
    const targets: string[] = []
    let signal: AbortSignal | undefined
    t.mock.method(globalThis, 'fetch', (target: string, init: RequestInit) => {
      targets.push(target)
      if (target === next) return fresh.promise
      if (target === url && operation !== 'head') return Response.json({ ...page, next: 'older' })
      signal = init.signal!
      return old.promise
    })
    const onRefresh = () => assert.fail()
    const reader = createHistory(url, onRefresh)
    if (operation !== 'head') await reader.load()
    const stale = operation === 'preview' ? reader.preview(first.id) : operation === 'compare' ? reader.compare()
      : reader.load(operation === 'cursor' ? 'older' : '')
    const loading = reader.sync({ url: next, onRefresh })
    assert.ok(signal?.aborted)
    const cleared = reader.getState()
    assert.ok(cleared.busy)
    assert.equal(cleared.page, undefined)
    assert.equal(cleared.from, '')
    assert.equal(cleared.to, '')
    fresh.resolve(Response.json({ entries: [], revision: '9' }))
    await loading
    const current = reader.getState()
    old.resolve(Response.json({ ...page, revision: '3', changes: [price] }))
    await stale
    assert.equal(reader.getState(), current)
    assert.deepEqual(current.page?.entries, [])
    assert.equal(current.preview, undefined)
    assert.equal(current.comparison, undefined)
    assert.equal(targets.at(-1), next)
  })
}

for (const change of ['record', 'unmount', 'read-only', 'callback']) {
  test('pending restoration uses only the current owner after a change of ' + change, async t => {
    const reply = Promise.withResolvers<Response>()
    const refreshes: string[] = []
    const targets: string[] = []
    const next = '/office/products/13/history'
    t.mock.method(globalThis, 'fetch', (target: string, init: RequestInit) => {
      targets.push(target)
      if (init.method === 'POST') return reply.promise
      if (target === next) return Response.json({ entries: [] })
      if (target === url) return Response.json(page)
      return Response.json({ changes: [price], revision: '2' })
    })
    const reader = createHistory(url, () => refreshes.push('old'))
    const stop = reader.subscribe(() => {})
    await reader.load()
    await reader.preview(first.id)
    reader.toggle('price')
    const write = reader.restore()
    const onRefresh = () => { refreshes.push('new') }
    if (change === 'unmount') {
      stop()
      assert.equal(reader.getState().writing, false)
      reader.subscribe(() => {})
    }
    await reader.sync({ url: change === 'record' ? next : url, onRefresh: change === 'read-only' ? undefined : onRefresh })
    await reader.restore()
    if (change === 'read-only') {
      await reader.preview(first.id)
      assert.equal(reader.getState().page?.restoreUrl, undefined)
      await reader.sync({ url, onRefresh })
      assert.equal(reader.getState().page?.restoreUrl, page.restoreUrl)
      await reader.restore()
    }
    const latest = reader.getState()
    reply.resolve(Response.json({ ok: true }))
    await write
    await reader.restore()
    assert.deepEqual(refreshes, change === 'callback' ? ['new'] : [])
    assert.deepEqual(targets, [url, page.restoreUrl + '?version=' + first.id, page.restoreUrl,
      change === 'record' ? next : url, ...(change === 'read-only' ? [url] : [])])
    if (change !== 'callback') assert.equal(reader.getState(), latest)
    else assert.equal(reader.getState().notice, 'Selected fields restored.')
    assert.equal(reader.getState().preview, undefined)
    assert.equal(reader.getState().busy, false)
  })
}

test('a refresh that switches the target must not reload the new page twice or overwrite its notice', async t => {
  const next = '/office/products/13/history'
  const targets: string[] = []
  t.mock.method(globalThis, 'fetch', (target: string, init: RequestInit) => {
    targets.push(target)
    if (init.method === 'POST') return Response.json({ ok: true })
    if (target === next) return Response.json({ entries: [] })
    if (target === url) return Response.json(page)
    return Response.json({ changes: [price], revision: '2' })
  })
  let loading: Promise<unknown> | void = undefined
  const reader = createHistory(url, () => { loading = reader.sync({ url: next }) })
  await reader.load()
  await reader.preview(first.id)
  reader.toggle('price')
  await reader.restore()
  await loading
  assert.deepEqual(targets, [url, page.restoreUrl + '?version=' + first.id, page.restoreUrl, next])
  assert.deepEqual(reader.getState().page?.entries, [])
  assert.equal(reader.getState().notice, undefined)
})

for (const [status, message, body] of [
  [200, /restored/], [403, /could not be restored/], [409, /changed/], [503, /Could not confirm/],
  [200, /Could not confirm/, { ok: 'false' }], [200, /Could not confirm/, { ok: {} }],
  [200, /Could not confirm/, null],
  [202, /Could not confirm/, { ok: true, processing: 'pending' }], [304, /Could not confirm/, null],
] as const) {
  const outcome = body === undefined ? String(status) : status + ' with ' + (body ? JSON.stringify(body) : 'empty body')
  test('restore uses the preview revision, only checked fields and a single write on HTTP ' + outcome, async t => {
    let refreshes = 0
    const reader = createHistory(url, () => refreshes++)
    const stop = reader.subscribe(() => {})
    const writes: unknown[] = []
    let loads = 0
    t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
      if (target === url) {
        loads++
        return Response.json({ ...page, revision: loads > 1 ? '4' : '2' })
      }
      if (target === page.restoreUrl + '?version=' + first.id) {
        return Response.json({ revision: '3', changes: [price, { ...price, key: 'name' }] })
      }
      assert.equal(target, page.restoreUrl)
      assert.equal(init.method, 'POST')
      writes.push(JSON.parse(String(init.body)))
      if (body === null) return new Response(null, { status })
      return Response.json(body ?? { ok: status === 200 }, { status })
    })
    await reader.load()
    await reader.preview(first.id)
    reader.toggle('private')
    await reader.restore()
    assert.equal(writes.length, 0)
    reader.toggle('price')
    await Promise.all([reader.restore(), reader.restore()])
    assert.equal(reader.getState().preview, undefined)
    assert.equal(reader.getState().page?.revision, '4')
    assert.match(reader.getState().notice!, message)
    assert.deepEqual(writes, [{ version: first.id, revision: '3', fields: ['price'] }])
    assert.equal(refreshes, 1)
    assert.equal(loads, 2)
    stop()
  })
}

test('audit grid projects only summary fields and uses stable, translated event names', () => {
  const event = { ...second, resource: 'products', recordId: '12', outcome: 'success', changes: [price], metadata: { note: 'private' } }
  const data = auditGrid({ url: '/audit', entries: [event] }, 'ru')
  assert.equal(data.label, 'Журнал аудита')
  assert.equal(data.rows[0].id, second.id)
  assert.equal(data.rows[0].values.event, 'Запись изменена')
  assert.doesNotMatch(JSON.stringify(data.rows), /private|price/)
  assert.equal(eventTitle({ ...second, kind: 'constructor' }, 'ru'), 'constructor')
  const restored = { ...second, kind: 'record.version_restored', action: 'restore_version' }
  assert.equal(eventTitle(restored, 'en'), 'Version restored')
  assert.equal(eventTitle({ ...restored, restoredFrom: '8' }, 'ru'), 'Восстановлено из версии №8')
  assert.equal(versionLabel(first, 'ru'), 'Версия 1')
})

test('export summaries describe collection size without exposing private metadata or inventing a row ID', () => {
  const event = { ...first, kind: 'resource.export', resource: 'demo-orders', recordId: '', outcome: 'success',
    exportFormat: 'xlsx', exportRows: 0, metadata: { search: 'private' } }
  const data = auditGrid({ url: '/audit', entries: [event] }, 'en')
  assert.equal(data.rows[0].values.event, 'Export · XLSX · 0 records')
  assert.equal(data.rows[0].values.record, 'demo-orders')
  assert.doesNotMatch(JSON.stringify(data.rows), /private/)
  assert.equal(eventTitle({ ...event, exportFormat: 'csv', exportRows: 21 }, 'ru'), 'Экспорт · CSV · 21 запись')
  assert.equal(eventTitle({ ...event, exportRows: 1, exportSkipped: 2 }, 'ru'), 'Экспорт · XLSX · 1 запись · Пропущено 2')
  assert.equal(eventTitle({ ...event, exportRows: undefined, outcome: 'denied' }, 'en'), 'Export · XLSX')
  assert.equal(eventTitle({ ...event, kind: 'record.created' }, 'en'), 'Record created')
})

test('timeline and audit use localized labels without changing source and outcome keys', () => {
  for (const [source, sourceLabel, outcome, outcomeLabel] of [
    ['panel', 'Админка', 'success', 'Успешно'],
    ['api', 'API', 'denied', 'Отказано'],
    ['queue', 'Очередь', 'error', 'Ошибка'],
    ['cli', 'Командная строка', 'success', 'Успешно'],
    ['gateway', 'gateway', 'external', 'external'],
  ]) {
    const event = { ...first, source, outcome, resource: 'products', recordId: '12' }
    assert.equal(eventActor(event, 'ru'), [first.actor, sourceLabel, outcomeLabel].join(' · '))
    const row = auditGrid({ url: '/audit', entries: [event] }, 'ru').rows[0]
    assert.equal(row.values.source, sourceLabel)
    assert.equal(row.values.outcome, outcomeLabel)
  }
  assert.deepEqual(auditSuggestions('source', 'ru')?.[0], { value: 'panel', label: 'Админка' })
  assert.deepEqual(auditSuggestions('outcome', 'ru')?.[0], { value: 'success', label: 'Успешно' })
})

test('advanced filters preserve UTC day boundaries and direct focus to invalid input', () => {
  assert.equal(secondaryAuditFilter('recordId'), true)
  assert.equal(secondaryAuditFilter('actor'), false)
  assert.equal(auditInvalidField({ actor: '42' }), 'actor')
  assert.equal(auditInvalidField({ from: '2026-12-19', until: '2026-12-18' }), 'until')
  assert.equal(auditPeriod({}, 'en'), '')
  const bounds = auditPeriod({ from: '2026-12-17', until: '2026-12-17' }, 'ru').split(' – ')
  assert.equal(bounds.length, 2)
  assert.notEqual(bounds[0], bounds[1])
  assert.match(bounds[0], /2026/)
})

test('audit filters accept inclusive date ranges and require a namespaced actor', () => {
  assert.equal(auditFilterError({ actor: 'flint-admin/7', from: '2026-02-03', until: '2026-02-03' }), '')
  for (const actor of ['staff', 'staff/', '/7']) assert.ok(auditFilterError({ actor }))
  assert.ok(auditFilterError({ from: '2026-02-04', until: '2026-02-03' }))
})

test('history amounts preserve individual minor units, signs and empty values', () => {
  assert.equal(display('9007199254740993', 'en', 'USD'), '$90,071,992,547,409.93')
  assert.match(display('-1', 'ru', 'RUB'), /-0,01/)
  assert.equal(display('', 'ru', 'RUB'), '—')
})

test('a cursor from an older revision reloads from the top before offering comparisons', async t => {
  const requests: string[] = []
  const latest = { ...second, id: '9007199254741003', revision: '3' }
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    requests.push(target)
    if (requests.length === 1) return Response.json({ ...page, entries: [second], next: 'batch' })
    if (target.includes('cursor=')) return Response.json({ ...page, revision: '3', entries: [first] })
    return Response.json({ ...page, revision: '3', entries: [latest, second] })
  })
  const history = createHistory(url, () => {})
  await history.load()
  await history.load('batch')
  const current = history.getState()
  assert.deepEqual(requests, [url, url + '?cursor=batch', url])
  assert.deepEqual(current.page?.entries, [latest, second])
  assert.equal(current.from, second.id)
  assert.equal(current.to, latest.id)
})

test('invalid comparison or preview payloads are errors, never a report of no differences', async t => {
  t.mock.method(globalThis, 'fetch', async (target: string) => {
    if (target === url) return Response.json(page)
    return Response.json({ revision: '2' })
  })
  const history = createHistory(url, () => {})
  await history.load()
  await history.compare()
  assert.ok(history.getState().error)
  assert.equal(history.getState().comparison, undefined)
  await history.load()
  await history.preview(first.id)
  assert.ok(history.getState().error)
  assert.equal(history.getState().preview, undefined)
})

test('loss of the restore response reloads the record and history without resubmitting', async t => {
  let writes = 0
  let refreshes = 0
  t.mock.method(globalThis, 'fetch', async (target: string, init: RequestInit) => {
    if (init.method === 'POST') {
      writes++
      throw new TypeError('offline')
    }
    if (target === url) return Response.json({ ...page, revision: writes ? '3' : '2' })
    return Response.json({ revision: '2', changes: [price] })
  })
  const history = createHistory(url, () => refreshes++)
  const stop = history.subscribe(() => {})
  await history.load()
  await history.preview(first.id)
  history.toggle('price')
  await history.restore()
  assert.equal(history.getState().notice, 'Could not confirm restoration. Review the current version.')
  assert.equal(history.getState().page?.revision, '3')
  assert.equal(history.getState().preview, undefined)
  assert.equal(writes, 1)
  assert.equal(refreshes, 1)
  stop()
})
