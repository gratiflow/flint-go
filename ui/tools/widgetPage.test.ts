import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import test, { type TestContext } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import type { ListProps } from '../src/shared/contracts.ts'
import { bridgeWidgetReturn, restoreWidgetReturn } from '../src/shared/widgetReturn.ts'
import { ensureLocale, registerMessages, translate } from '../src/shared/locale.ts'
import { gridActions, type GridState } from '../src/shared/standaloneGrid.ts'
import { createResourceList } from '../src/shared/resourceList.ts'
import { widgetVisit, watchWidgetReturn } from '../src/shared/widgetVisit.ts'
import { createWidgetPage, type WidgetNode, type WidgetPageProps } from '../src/shared/widgetPage.ts'

function node(key: string): WidgetNode {
  return { key, kind: 'resource-list', url: '/office/desk/_widgets/' + key, span: 6, title: key, workspaceKey: 'grid:desk.' + key }
}
const a = node('left')
const b = node('right')
const page = { id: 'desk', scope: 'account', widgets: [a, b] }
function list(widget: WidgetNode, ids = ['1', '2']): ListProps {
  return {
    resource: { key: 'orders', title: 'Orders', canCreate: false, url: widget.url!, fields: [],
      filters: [{ key: 'q', kind: 'search', label: 'Search' }] },
    page: 1, total: ids.length, pageSize: 2,
    rows: ids.map(id => ({ id, values: { name: id }, revision: '1', editUrl: '/edit/' + id,
      recordActions: [{ key: 'confirm', url: widget.url + '/confirm/' + id }] })),
    recordActions: [{ key: 'confirm', label: 'Confirm' }],
    bulkUpdates: [{ url: '/mark', label: 'Mark' }],
    requiredFilters: { status: widget.key },
  }
}

async function setup(t: TestContext, callback?: WidgetPageProps['onCommitted']) {
  const calls: string[] = []
  const root = new EventTarget() as HTMLElement
  const document = { querySelector: () => null }
  const window = { location: { href: 'https://app.test/office/desk' } }
  for (const [key, value] of Object.entries({ document, window })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, key, previous)
      else Reflect.deleteProperty(globalThis, key)
    })
  }
  const visit = { scope: page.scope, positions: new Map() }
  const runtime = createWidgetPage(page, {}, visit, () => callback)
  const left = runtime.sources.get('left')!
  const right = runtime.sources.get('right')!
  const response = {
    read: async (url: string) => Response.json(list(url.startsWith(a.url!) ? a : b)),
    write: async () => Response.json({ location: a.url, committed: true }),
  }
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    calls.push(init.method + ' ' + url)
    return init.method === 'GET' ? response.read(url) : response.write()
  })
  t.after(left.mount(root))
  t.after(right.mount(root))
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + b.url])
  const stores = [left, right].map(source => {
    const store = createResourceList(source.getSnapshot().list!, {} as never, 'en', () => {}, source)
    const unmount = store.mount()
    let previous = source.getSnapshot().list
    const unsubscribe = source.subscribe(() => {
      const current = source.getSnapshot().list
      if (current && previous !== current) {
        previous = current
        store.sync(current, 'en')
      }
    })
    let active = true
    const stop = () => {
      if (!active) return
      active = false
      unsubscribe()
      unmount()
    }
    t.after(stop)
    return { store, stop }
  })
  calls.length = 0
  return { left, right, calls, response, runtime, visit, first: stores[0].store, second: stores[1].store, stopFirst: stores[0].stop }
}

test('same resource, independent query, workspace key, selection, exporter and revocation', async t => {
  const { calls, first, second, left, right, response, runtime } = await setup(t)
  assert.equal(left.getSnapshot().list?.widgetWorkspaceKey, 'grid:desk.left')
  assert.equal(right.getSnapshot().list?.widgetWorkspaceKey, 'grid:desk.right')
  assert.notEqual(first.getSnapshot().exporter, second.getSnapshot().exporter)
  first.getSnapshot().list.selection.selectLoaded()
  assert.equal(first.getSnapshot().list.selection.count, 2)
  assert.equal(second.getSnapshot().list.selection.count, 0)
  response.read = async () => Response.json(list(a, ['2']))
  await runtime.controller.refresh('left')
  assert.deepEqual(first.getSnapshot().selected.map(row => row.id), ['2'])
  assert.deepEqual(second.getSnapshot().list.rows.map(row => row.id), ['1', '2'])
  first.getSnapshot().list.search('Anna')
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url + '?filter.q=Anna'])
  response.read = async () => Response.json({}, { status: 403 })
  await assert.rejects(runtime.controller.refresh('left'))
  assert.equal(left.getSnapshot().list, undefined)
  assert.ok(right.getSnapshot().list)
  await assert.rejects(runtime.controller.refresh('missing'), /Unknown widget/)
  assert.equal(calls.length, 3)
})

test('late read, failed filter request and retry never apply an unconfirmed query', async t => {
  const { left, response, calls, visit } = await setup(t)
  const stale = Promise.withResolvers<Response>()
  response.read = async url => url.endsWith('old') ? stale.promise : Response.json(list(a, ['new']))
  left.navigate('/bad?filter.q=old')
  left.navigate('/bad?filter.q=new')
  await setImmediate()
  stale.resolve(Response.json(list(a, ['old'])))
  await setImmediate()
  assert.equal(left.getSnapshot().list?.rows?.[0].id, 'new')
  assert.deepEqual(calls, ['GET ' + a.url + '?filter.q=old', 'GET ' + a.url + '?filter.q=new'])
  response.read = async () => Response.json({}, { status: 500 })
  left.navigate(a.url!)
  await setImmediate()
  assert.equal(left.getSnapshot().error, true)
  assert.match(visit.positions.get('left').url, /filter.q=new$/)
  response.read = async () => Response.json(list(a))
  left.retry()
  await setImmediate()
  assert.equal(calls.at(-1), 'GET ' + a.url + '?view=~')
  assert.equal(left.getSnapshot().list?.widgetQuery, '?view=~')
})

test('an uncertain command stays locked through renders, locale changes and earlier reads', async t => {
  const { calls, first, left, response } = await setup(t)
  const attempt = () => {
    const view = first.getSnapshot().list
    view.rowActions(view.rows[0]).find(command => command.key === 'confirm')!.run({} as HTMLElement)
  }
  const writing = Promise.withResolvers<Response>()
  const reading = Promise.withResolvers<Response>()
  response.write = () => writing.promise
  response.read = () => reading.promise
  attempt()
  await setImmediate()
  const pending = left.refresh()
  writing.reject(new Error('Lost command response'))
  await setImmediate()
  assert.equal(first.actions.getState().needsRefresh, true)
  reading.resolve(Response.json(list(a)))
  await pending
  first.sync({ ...left.getSnapshot().list! }, 'en')
  first.sync(left.getSnapshot().list!, 'ru')
  attempt()
  await setImmediate()
  assert.deepEqual(calls, ['POST ' + a.url + '/confirm/1', 'GET ' + a.url])
  assert.equal(first.actions.getState().needsRefresh, true)
  response.read = async () => Response.json({}, { status: 500 })
  await assert.rejects(left.refresh())
  assert.equal(first.actions.getState().needsRefresh, true)
  response.read = async () => Response.json(list(a))
  left.retry()
  await setImmediate()
  assert.equal(first.actions.getState().needsRefresh, false)
  assert.equal(calls.filter(call => call.startsWith('POST')).length, 1)
})

test('only explicit commits notify, even if the following read or the hook fails', async t => {
  const commits: unknown[] = []
  const { calls, first, response, left } = await setup(t, event => {
    commits.push(event)
    throw new Error('Host hook failed')
  })
  const run = () => {
    const snapshot = first.getSnapshot()
    const command = snapshot.list.rowActions(snapshot.list.rows[0]).find(control => control.key === 'confirm')!
    command.run({} as HTMLElement)
  }
  response.write = async () => Response.json({ location: a.url })
  run()
  await setImmediate()
  assert.deepEqual(commits, [])
  response.write = async () => Response.json({ location: a.url, committed: true })
  response.read = async () => Response.json({}, { status: 500 })
  run()
  await setImmediate()
  assert.equal(left.getSnapshot().error, true)
  left.retry()
  await setImmediate()
  assert.deepEqual(commits, [{ widgetKey: 'left', actionKey: 'confirm' }])
  assert.deepEqual(calls.map(call => call.split(' ')[0]), ['POST', 'GET', 'POST', 'GET', 'GET'])
})

test('several refreshes while editing share one post-save read, disposal cancels pending requests', async t => {
  const { calls, runtime, first, left } = await setup(t)
  const close = first.trackEditor()
  const pending = [runtime.controller.refresh('left'), runtime.controller.refresh('left'), first.getSnapshot().list.refresh()]
  assert.deepEqual(calls, [])
  assert.equal(left.getSnapshot().pendingRefresh, true)
  assert.equal(first.getSnapshot().pendingRefresh, true)
  assert.equal(first.getSnapshot().list.editingCell, true)
  await left.reload()
  assert.equal(!!left.getSnapshot().pendingRefresh, false)
  close()
  await Promise.all(pending)
  assert.deepEqual(calls, ['GET ' + a.url])
  const release = first.trackEditor()
  const afterCancel = runtime.controller.refresh('left')
  assert.equal(left.getSnapshot().pendingRefresh, true)
  release()
  await afterCancel
  assert.equal(!!left.getSnapshot().pendingRefresh, false)
  assert.equal(calls.length, 2)
  assert.equal(!!first.getSnapshot().pendingRefresh, false)
  const source = createWidgetPage(page, {}, { scope: page.scope, positions: new Map() }, () => undefined).sources.get('left')!
  const stop = source.mount(new EventTarget() as HTMLElement)
  source.setEditing(true)
  const read = source.refresh()
  stop()
  await assert.rejects(read, { name: 'AbortError' })
  assert.equal(calls.length, 2)
})

test('retry reads again after a denied batch refresh unmounts only the list', async t => {
  const { calls, first, left, response, stopFirst } = await setup(t)
  first.setBatchSelection(['1'])
  response.read = async () => Response.json({}, { status: 403 })
  await first.actions.refresh(left.getSnapshot().list!, false)
  assert.equal(left.getSnapshot().list, undefined)
  stopFirst()
  response.read = async () => Response.json(list(a, ['3']))
  left.retry()
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url])
  assert.deepEqual(left.getSnapshot().list?.rows?.map(row => row.id), ['3'])
})

test('retry waits for the batch editor to close when the failed read retains the list', async t => {
  const { calls, first, left, response } = await setup(t)
  first.setBatchSelection(['1'])
  response.read = async () => Response.json({}, { status: 500 })
  await first.actions.refresh(left.getSnapshot().list!, false)
  assert.ok(left.getSnapshot().list)
  response.read = async () => Response.json(list(a))
  left.retry()
  await setImmediate()
  assert.equal(left.getSnapshot().pendingRefresh, true)
  assert.deepEqual(calls, ['GET ' + a.url])
  first.setBatchSelection()
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url])
  assert.equal(!!left.getSnapshot().error, false)
})

test('mount replay and stale cleanup keep refresh deferred until the live editor closes', async t => {
  const { calls, first, left, stopFirst } = await setup(t)
  first.setBatchSelection(['1'])
  const pending = left.refresh()
  stopFirst()
  const stop = first.mount()
  await setImmediate()
  assert.deepEqual(calls, [])
  first.setBatchSelection()
  await pending
  assert.deepEqual(calls, ['GET ' + a.url])

  const closeOld = first.trackEditor()
  stop()
  const next = createResourceList(left.getSnapshot().list!, {} as never, 'en', () => {}, left)
  t.after(next.mount())
  const close = next.trackEditor()
  const deferred = left.refresh()
  closeOld()
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url])
  close()
  await deferred
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url])
})

test('only the opaque visit id reaches history, another scope or a new link starts fresh', () => {
  let id: string | undefined
  const router = { restore: () => id, remember: (next: string) => { id = next } } as Parameters<typeof widgetVisit>[0]
  const original = widgetVisit(router, page)
  original.positions.set('left', { url: a.url + '?filter.q=Anna' })
  assert.match(id!, /^[0-9a-f]{32}$/)
  assert.equal(widgetVisit(router, page), original)
  assert.equal(widgetVisit(router, { ...page, scope: 'preview' }).positions.size, 0)
  id = undefined
  assert.equal(widgetVisit(router, page).positions.size, 0)
})

test('card navigation carries the visit token only to matching screens and unregisters at unmount', async t => {
  await setup(t)
  let memory: Record<string, string> = {}
  let before: ((event: object) => void) | undefined
  const router = {
    restore: (key: string) => memory[key],
    remember: (id: string, key: string) => { memory[key] = id },
    on: (event: string, handler: typeof before) => {
      assert.equal(event, 'beforeUpdate')
      before = handler
      return () => { before = undefined }
    },
  } as unknown as Parameters<typeof watchWidgetReturn>[0] & Parameters<typeof widgetVisit>[0]
  const origin = widgetVisit(router, page)
  origin.positions.set('left', { url: a.url + '?filter.q=Anna' })
  origin.positions.set('right', { url: b.url + '?page=4' })
  const off = watchWidgetReturn(router, origin)
  const card = { component: 'Flint/Resources/Show', props: { resource: { url: a.url } }, rememberedState: {} }
  before!({ detail: { page: card } })
  off()
  assert.equal(before, undefined)
  assert.deepEqual(Object.values(card.rememberedState), Object.values(memory))
  memory = card.rememberedState
  const leave = watchWidgetReturn(router)
  const destination = { props: { widgetPage: page }, rememberedState: {} }
  before!({ detail: { page: destination } })
  memory = destination.rememberedState
  leave()
  assert.equal(widgetVisit(router, page), origin)
  assert.deepEqual([...origin.positions.values()], [{ url: a.url + '?filter.q=Anna' }, { url: b.url + '?page=4' }])
})

test('personal views with the same name read and write separate keys and revisions', async t => {
  const { left, right } = await setup(t)
  const workspace = { url: '/office/workspace', scope: 'account', entries: {
    'grid:desk.left': { revision: '4', value: { views: [{ name: 'Mine', id: 'user:1' }] } },
    'grid:desk.right': { revision: '9', value: { views: [{ name: 'Mine', id: 'user:2' }] } },
  } }
  const requests: object[] = []
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    const { key, revision, value } = JSON.parse(String(init.body))
    requests.push({ key, revision, url })
    return Response.json({ revision: String(Number(revision) + 1), value })
  })
  for (const [source, id] of [[left, 'user:1'], [right, 'user:2']] as const) {
    const props = { ...source.getSnapshot().list!, workspace }
    const store = createResourceList(props, {} as never, 'en', () => {}, source)
    t.after(store.mount())
    assert.deepEqual(store.getSnapshot().list.views.items.map(view => view.id), [id])
    store.getSnapshot().list.views.rename(id, 'Renamed')
    await setImmediate()
  }
  assert.deepEqual(requests, [
    { key: 'grid:desk.left', revision: '4', url: workspace.url },
    { key: 'grid:desk.right', revision: '9', url: workspace.url },
  ])
})

for (const scope of ['widgetScope', 'exportContext']) test('load more rejects a different ' + scope + ' and retries from the first chunk', async t => {
  const { calls, left, first, response } = await setup(t)
  let context = 'A'
  response.read = async url => {
    const next = url.includes('cursor')
    const data = list(a, next ? ['2'] : ['1'])
    return Response.json({
      ...data, rows: data.rows!.map(row => ({ ...row, exportContext: context })),
      gridAutoLoad: false, gridPager: next ? {} : { next: a.url + '?cursor=2' },
      [scope]: context, ...(scope === 'exportContext' && { exportFormats: ['csv'], exportUrl: '/export' }),
    })
  }
  await left.refresh()
  first.getSnapshot().list.selection.selectLoaded()
  assert.equal(first.getSnapshot().list.selection.count, 1)
  context = 'B'
  left.append()
  await setImmediate()
  assert.equal(left.getSnapshot().error, true)
  assert.equal(left.getSnapshot().list, undefined)
  left.retry()
  await setImmediate()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url + '?cursor=2', 'GET ' + a.url])
  assert.equal(first.getSnapshot().list.selection.count, 0)
  assert.deepEqual(left.getSnapshot().list?.rows?.map(row => row.exportContext), ['B'])
})

test('load more appends unique rows and refresh reads only the first page', async t => {
  const { calls, left, first, response } = await setup(t)
  response.read = async url => Response.json({
    ...list(a, url.includes('cursor') ? ['2', '3'] : ['1', '2']), gridAutoLoad: false,
    gridPager: url.includes('cursor') ? {} : { next: a.url + '?cursor=2' },
  })
  await left.refresh()
  first.getSnapshot().list.selection.selectLoaded()
  first.getSnapshot().list.pager.loadMore!()
  await setImmediate()
  assert.deepEqual(first.getSnapshot().list.rows.map(row => row.id), ['1', '2', '3'])
  assert.deepEqual(first.getSnapshot().selected.map(row => row.id), ['1', '2'])
  assert.equal(first.getSnapshot().list.pager.loadMore, undefined)
  await left.refresh()
  assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url + '?cursor=2', 'GET ' + a.url])
  assert.deepEqual(first.getSnapshot().list.rows.map(row => row.id), ['1', '2'])
})

test('a committed action refreshes only the requested neighbour and supersedes its earlier read', async t => {
  const { calls, first, response, right } = await setup(t, (event, controller) =>
    event.actionKey === 'confirm' ? controller.refresh('right') : undefined)
  right.navigate(b.url + '?filter.q=Desk')
  await setImmediate()
  calls.length = 0
  const old = Promise.withResolvers<Response>()
  let reads = 0
  response.read = async url => url.startsWith(a.url!) ? Response.json(list(a)) :
    ++reads === 1 ? old.promise : Response.json(list(b, ['after']))
  const started = right.refresh()
  const snapshot = first.getSnapshot()
  snapshot.list.rowActions(snapshot.list.rows[0]).find(command => command.key === 'confirm')!.run({} as HTMLElement)
  await setImmediate()
  old.resolve(Response.json(list(b, ['before'])))
  await assert.rejects(started, { name: 'AbortError' })
  assert.deepEqual(right.getSnapshot().list?.rows?.map(row => row.id), ['after'])
  assert.deepEqual(calls, [
    'GET ' + b.url + '?filter.q=Desk', 'POST ' + a.url + '/confirm/1',
    'GET ' + b.url + '?filter.q=Desk', 'GET ' + a.url,
  ])
})

test('bulk-only capabilities keep revision-bound selection without a row command', async t => {
  const { first } = await setup(t)
  const props = list(a)
  props.recordActions = [{ key: 'confirm', label: 'Confirm', bulkOnly: true, bulkUrl: '/bulk' }]
  first.sync(props, 'en')
  const row = first.getSnapshot().list.rows[0]
  assert.equal(first.getSnapshot().list.rowActions(row).some(command => command.key === 'confirm'), false)
  first.getSnapshot().list.selection.toggle(row)
  assert.equal(first.getSnapshot().list.selection.count, 1)
  assert.equal(first.getSnapshot().list.bulkActions.find(command => command.key === 'confirm')?.disabled, false)
})

for (const mount of ['/office', '/']) {
  test('independent history revalidation restores only confirmed queries to the matching entry at ' + mount, t => {
    const scope = mount === '/' ? '/' : mount + '/'
    const storage = new Map([['flint:history-session:' + scope, 'private-binding']])
    const key = 'flint:widget-return:' + scope
    let reloads = 0
    let type = 'reload'
    const win = Object.assign(new EventTarget(), {
      location: { href: 'https://app.test' + scope + 'order-desk', pathname: scope + 'order-desk', reload: () => { reloads++ } },
      navigation: Object.assign(new EventTarget(), { currentEntry: { key: 'card' } }),
    })
    let binding = 'private-binding'
    const globals = {
      window: win,
      document: { querySelector: (selector: string) => ({ content: selector.includes('base-path') ? mount : binding }) },
      sessionStorage: {
        getItem: (key: string) => storage.get(key),
        removeItem: (key: string) => storage.delete(key),
        setItem: (key: string, value: string) => storage.set(key, value),
      },
      performance: { getEntriesByType: () => [{ type }] },
    }
    for (const [name, value] of Object.entries(globals)) {
      const previous = Object.getOwnPropertyDescriptor(globalThis, name)
      Object.defineProperty(globalThis, name, { configurable: true, value })
      t.after(() => {
        if (previous) Object.defineProperty(globalThis, name, previous)
        else Reflect.deleteProperty(globalThis, name)
      })
    }
    const root = scope + 'order-desk/_widgets/'
    const nodes = ['confirmed', 'processing'].map(key => ({ ...node(key), url: root + key }))
    const screen = { ...page, widgets: nodes }
    const visit = {
      scope: page.scope, scroll: 222, positions: new Map([
        ['confirmed', { url: root + 'confirmed?filter.search=north&ids=42', record: '42', appends: 2, left: 15, top: 8 }],
        ['processing', { url: root + 'processing?filter.search=south', record: '99', left: 0, top: 2 }],
      ]),
    }
    const detach = bridgeWidgetReturn(visit, page.id, 'desk')
    const traverse = () => win.dispatchEvent(new Event('flint:history-revalidate'))
    const hide = () => win.dispatchEvent(new Event('pagehide'))
    hide()
    assert.equal(storage.has(key), false)
    win.navigation.currentEntry.key = 'desk'
    traverse()
    win.navigation.currentEntry.key = 'card'
    hide()
    assert.equal(storage.has(key), false)
    // Execute the actual independent document guard. Back must force an
    // authoritative document GET before the query can be reused.
    runInNewContext(readFileSync(new URL('../src/native/session-history.js', import.meta.url), 'utf8'), {
      ...globals, URL, CustomEvent,
      document: { ...globals.document, currentScript: { src: 'https://app.test' + scope + 'csrf-native.js', hasAttribute: () => false } },
    })
    win.navigation.dispatchEvent(Object.assign(new Event('navigate'), { navigationType: 'traverse', destination: { sameDocument: true } }))
    win.navigation.currentEntry.key = 'desk'
    win.dispatchEvent(new Event('popstate'))
    assert.equal(reloads, 1)
    assert.equal(storage.has(key), false)
    hide()
    const saved = storage.get(key)!
    assert.ok(saved)
    assert.doesNotMatch(saved, /private-binding|42|99|record|_widgets|ids=/)
    const result = restoreWidgetReturn(screen)!
    assert.equal(result.scroll, 222)
    assert.deepEqual([...result.positions.values()], [
      { url: root + 'confirmed?filter.search=north', appends: 2, left: 15, top: 8 },
      { url: root + 'processing?filter.search=south', left: 0, top: 2 },
    ])
    assert.equal(restoreWidgetReturn(screen), undefined)
    storage.set(key, saved)
    assert.equal(restoreWidgetReturn({ ...screen, scope: 'different-account' }), undefined)
    storage.set(key, saved)
    assert.equal(restoreWidgetReturn({ ...screen, id: 'different-page' }), undefined)
    storage.set(key, saved)
    type = 'navigate'
    assert.equal(restoreWidgetReturn(screen), undefined)
    type = 'reload'
    storage.set(key, saved)
    win.navigation.currentEntry.key = 'copied-link'
    assert.equal(restoreWidgetReturn(screen), undefined)
    storage.set(key, saved)
    win.navigation.currentEntry.key = 'desk'
    binding = 'changed'
    assert.equal(restoreWidgetReturn(screen), undefined)
    binding = ''
    assert.equal(restoreWidgetReturn(screen), undefined)
    detach()
    binding = 'private-binding'
    storage.delete(key)
    traverse()
    hide()
    assert.equal(storage.has(key), false)
  })
}

test('deferred list changes and compact tools have localized labels', async () => {
  await ensureLocale('ru')
  assert.equal(translate('en', 'Changes available'), 'Changes available')
  assert.equal(translate('ru', 'Changes available'), 'Есть изменения')
  assert.equal(translate('ru', 'More tools'), 'Ещё')
})

test('grid keeps the write locked until retry reads fresh rows without replaying the POST', async t => {
  const { calls, response } = await setup(t)
  window.location.href = 'https://app.test/admin/desk'
  const grid = { ...a, kind: 'grid' as const, url: '/admin/grid' }
  const screen = createWidgetPage({ ...page, widgets: [grid] }, {}, { scope: page.scope, positions: new Map() }, () => undefined)
  const source = screen.sources.get(a.key)!
  const success = async () => Response.json({ grid: { title: 'Grid', rows: [], columns: [], emptyLabel: '' } })
  response.read = success
  t.after(source.mount(new EventTarget() as HTMLElement))
  await setImmediate()
  const states: GridState[] = []
  const actions = gridActions({} as never, state => states.push(state), source)
  t.after(actions.dispose)
  const write = { key: 'save', label: 'Save', method: 'POST' as const, url: '/admin/save' }
  calls.length = 0
  response.read = async () => new Response(null, { status: 500 })
  await actions.run(write, null)
  assert.equal(states.at(-1)?.saved, true)
  assert.ok(states.at(-1)?.error)
  actions.refresh()
  await setImmediate()
  assert.ok(states.at(-1)?.error)
  await actions.run(write, null)
  response.read = success
  source.retry()
  assert.ok(states.at(-1)?.error)
  await setImmediate()
  assert.deepEqual(states.at(-1), { busy: false })
  assert.deepEqual(calls, ['POST https://app.test/admin/save', 'GET /admin/grid', 'GET /admin/grid', 'GET /admin/grid'])
  calls.length = 0
  const stale = Promise.withResolvers<Response>()
  response.read = () => stale.promise
  const earlier = source.refresh()
  response.write = async () => { throw new Error('Lost command response') }
  await actions.run(write, null)
  stale.resolve(await success())
  await earlier
  await actions.run(write, null)
  assert.ok(states.at(-1)?.error)
  assert.deepEqual(calls, ['GET /admin/grid', 'POST https://app.test/admin/save'])
  response.read = success
  await source.refresh()
  assert.deepEqual(states.at(-1), { busy: false })
})

test('append keeps earlier row, bulk and batch grants but removes grants when a duplicate supersedes a row', async t => {
  const { left, response, first } = await setup(t)
  response.read = async url => {
    const chunk = url.split('cursor=')[1]
    const data = list(a, chunk === 'end' ? ['1'] : chunk ? ['2'] : ['1'])
    data.gridAutoLoad = false
    data.gridPager = { next: a.url + '?cursor=' + (chunk ? 'end' : 'next') }
    if (!chunk) {
      data.recordActions![0].bulkUrl = '/bulk'
      data.batchEdit = { applyUrl: '/apply', previewUrl: '/preview', columns: [],
        rows: { '1': { id: '1', revision: '1', values: {} } } }
    } else {
      delete data.recordActions
      delete data.bulkUpdates
      data.rows = data.rows!.map(({ id, values, revision }) => ({ id, values, revision }))
    }
    return Response.json(data)
  }
  await left.refresh()
  first.getSnapshot().list.selection.selectLoaded()
  left.append()
  await setImmediate()
  const { list: visible, selectedForUpdate } = first.getSnapshot()
  assert.deepEqual(selectedForUpdate.map(row => row.id), ['1'])
  assert.deepEqual(Object.keys(left.getSnapshot().list!.batchEdit!.rows), ['1'])
  assert.equal(visible.selection.count, 1)
  assert.ok(visible.rowActions(visible.rows[0]).some(action => action.key === 'confirm'))
  assert.ok(visible.bulkActions.some(action => action.key === 'confirm'))
  assert.ok(visible.bulkActions.some(action => action.label === 'Mark (1)'))
  left.append()
  await setImmediate()
  assert.equal(first.getSnapshot().list.selection.count, 0)
  assert.equal(left.getSnapshot().list?.batchEdit, undefined)
  assert.deepEqual(first.getSnapshot().catalog, [])
})

for (const param of ['cursor', 'page']) {
  test('Back replays fresh ' + param + ' links to the third chunk before scrolling, refresh resets depth', async t => {
    const { left, visit, calls, response } = await setup(t)
    let generation = 1
    response.read = async url => {
      const index = Number(url.split('=')[1] ?? generation * 10 + 1)
      if (param === 'cursor' && index === 22) return new Response(null, { status: 500 })
      return Response.json({ ...list(a, [String(index)]), gridAutoLoad: false,
        gridPager: { next: a.url + '?' + param + '=' + (index + 1) } })
    }
    await left.refresh()
    for (let i = 0; i < 2; i++) {
      left.append()
      await setImmediate()
    }
    const position = visit.positions.get(a.key)
    assert.equal(position.appends, 2)
    position.top = 230
    const returning = createWidgetPage(page, {}, visit, () => undefined).sources.get(a.key)!
    const offset = param === 'cursor' ? 30 : 20
    const scrollTo = t.mock.fn(() => assert.deepEqual(returning.getSnapshot().list?.rows?.map(row => row.id),
      [1, 2, 3].map(i => String(offset + i))))
    const root = Object.assign(new EventTarget(), { querySelector: () => ({ scrollTo }) })
    const previous = Object.getOwnPropertyDescriptor(globalThis, 'requestAnimationFrame')
    Object.defineProperty(globalThis, 'requestAnimationFrame', { configurable: true, value: queueMicrotask })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, 'requestAnimationFrame', previous)
      else Reflect.deleteProperty(globalThis, 'requestAnimationFrame')
    })
    generation++
    calls.length = 0
    t.after(returning.mount(root as unknown as HTMLElement))
    await setImmediate()
    if (param === 'cursor') {
      assert.equal(returning.getSnapshot().error, true)
      assert.equal(returning.getSnapshot().list, undefined)
      assert.equal(scrollTo.mock.callCount(), 0)
      assert.deepEqual(calls.splice(0), ['GET ' + a.url, 'GET ' + a.url + '?cursor=22'])
      generation++
      returning.retry()
      await setImmediate()
    }
    assert.deepEqual(scrollTo.mock.calls[0].arguments, [0, 230])
    await returning.refresh()
    assert.deepEqual(calls, ['GET ' + a.url, 'GET ' + a.url + '?' + param + '=' + (offset + 2),
      'GET ' + a.url + '?' + param + '=' + (offset + 3), 'GET ' + a.url])
    assert.equal(position.appends, undefined)
    assert.deepEqual(returning.getSnapshot().list?.rows?.map(row => row.id), [String(offset + 1)])
  })
}

test('bulk update eligibility is independent of the edit tool and still requires revision', async t => {
  const { first } = await setup(t)
  const props = list(a, ['1', '2', '3', '4'])
  props.rows = props.rows!.map((row, i) => ({ ...row, canBulkUpdate: [true, false, true, undefined][i],
    editUrl: i % 2 ? row.editUrl : undefined, revision: i === 2 ? undefined : '1' }))
  first.sync(props, 'en')
  first.getSnapshot().list.selection.selectLoaded()
  assert.deepEqual(first.getSnapshot().selected.map(row => row.id), ['1', '4'])
  assert.deepEqual(first.getSnapshot().selectedForUpdate.map(row => row.id), ['1', '4'])
})

test('creation and import explain their scope only when available in a widget', async t => {
  const { first } = await setup(t)
  await ensureLocale('ru')
  assert.equal(first.getSnapshot().scopeHint, undefined)
  const props = list(a)
  props.resource.canCreate = true
  first.sync(props, 'en')
  assert.equal(first.getSnapshot().scopeHint, 'New records follow resource rules without list filters.')
  first.sync({ ...props, importPreviewUrl: '/preview', importFormats: ['csv'] }, 'ru')
  assert.match(first.getSnapshot().scopeHint!, /без фильтров списка.*только в этой очереди/)
  assert.equal(createResourceList(props, {} as never, 'en', () => {}).getSnapshot().scopeHint, undefined)
})

test('fixed filters localize field, badge and choice labels and preserve unlabelled values', async t => {
  const { first } = await setup(t)
  await ensureLocale('ru')
  const props = list(a)
  props.resource.fields = [{ key: 'status', kind: 'text', label: 'Status', labels: { ru: 'Статус' }, read: true, create: false, update: false,
    nullable: false, required: false, filter: false, badges: { confirmed: {
      tone: 'info', label: 'Confirmed', labels: { ru: 'Подтверждён' },
    } } }]
  props.requiredFilterLabels = { zone: { label: 'Zone', labels: { ru: 'Зона' },
    choice: { label: 'North', labels: { ru: 'Север' } } } }
  props.requiredFilters = { status: 'confirmed', zone: '0', enabled: 'false', count: '0', note: '' }
  first.sync(props, 'ru')
  assert.deepEqual(first.getSnapshot().requiredFilters, [
    { key: 'status', label: 'Статус', value: 'Подтверждён' },
    { key: 'zone', label: 'Зона', value: 'Север' },
    { key: 'enabled', label: 'enabled', value: 'false' },
    { key: 'count', label: 'count', value: '0' },
    { key: 'note', label: 'note', value: 'Пустая строка' },
  ])
  first.sync({ ...props, requiredFilters: {} }, 'en')
  assert.deepEqual(first.getSnapshot().requiredFilters, [])
})

test('fixed filter choices can switch languages while a record name is always literal', async t => {
  const { first } = await setup(t)
  await ensureLocale('ru')
  const props = list(a)
  props.locale = 'en'
  props.resource.presentation = { grid: { views: [{ id: 'todo', name: 'Queue', names: { ru: 'Очередь' } }] } }
  props.requiredFilters = { stage: '1', author: '2' }
  props.requiredFilterLabels = { author: { label: 'Search' }, stage: { label: 'Stage', labels: { ru: 'Этап' },
    choice: { label: 'Проверка', labels: { ru: 'Проверка', en: 'Review' } } } }
  props.inlineChoices = { author: [{ value: '2', label: 'History' }] }
  first.sync(props, 'en')
  first.getSnapshot().list.selection.selectLoaded()
  for (const [language, label, value, view] of [['ru-KZ', 'Этап', 'Проверка', 'Очередь'], ['en', 'Stage', 'Review', 'Queue']]) {
    first.sync(props, language)
    assert.equal(first.getSnapshot().list.views.items[0].name, view)
    assert.equal(first.getSnapshot().list.selection.count, 2)
    assert.deepEqual(first.getSnapshot().requiredFilters, [
      { key: 'stage', label, value },
      { key: 'author', label: 'Search', value: 'History' },
    ])
  }
  assert.equal(props.locale, 'en')
})

test('a fixed choice retains the SDK fallback after opening a translated widget', async t => {
  const { first } = await setup(t)
  registerMessages('en', { 'Awaiting warehouse review': 'Pending verification' })
  const props = list(a)
  props.requiredFilters = { stage: 'draft', author: '2' }
  props.requiredFilterLabels = { stage: { label: 'Stage',
    choice: { label: 'На проверке', sourceLabel: 'Awaiting warehouse review', labels: { ru: 'На проверке' } } } }
  props.inlineChoices = { author: [{ value: '2', label: 'Awaiting warehouse review' }] }
  first.sync(props, 'ru')
  assert.equal(first.getSnapshot().requiredFilters[0].value, 'На проверке')
  first.sync(props, 'en')
  assert.deepEqual(first.getSnapshot().requiredFilters.map(item => item.value), ['Pending verification', 'Awaiting warehouse review'])
})

test('fixed trash choices can use the built-in dictionary', async t => {
  const { first } = await setup(t)
  await ensureLocale('ru')
  const props = list(a)
  props.resource.softDelete = true
  props.requiredFilters = { deleted: 'only' }
  props.requiredFilterLabels = { deleted: { label: 'Deleted', choice: { label: 'Deleted only' } } }
  first.sync(props, 'ru')
  assert.equal(first.getSnapshot().requiredFilters[0].value, 'Только удалённые')
})
